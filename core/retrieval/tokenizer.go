package retrieval

import (
	"encoding/binary"
	"math"
	"strings"
	"unicode"
)

const maxFTSQueryTerms = 64

// TokenizeForFTS preprocesses mixed CJK and ASCII/Latin text for SQLite FTS5
// (unicode61 tokenizer) without external dictionary dependencies.
//
// Rules:
//   - ASCII/Latin/numeric runs (non-Han letters & digits) are lowercased and kept as words.
//   - Contiguous CJK Han runs are expanded into overlapping bigrams followed by single characters
//     (e.g., "飞书审批" -> "飞书 书审 审批 飞 书 审 批").
//   - Punctuation and symbols act as token boundaries and are stripped.
func TokenizeForFTS(text string) string {
	if text == "" {
		return ""
	}

	runes := []rune(text)
	tokens := make([]string, 0, len(runes))

	i := 0
	for i < len(runes) {
		r := runes[i]
		switch {
		case isHan(r):
			start := i
			for i < len(runes) && isHan(runes[i]) {
				i++
			}
			run := runes[start:i]
			// Emit overlapping bigrams first for phrase precision.
			for j := 0; j < len(run)-1; j++ {
				tokens = append(tokens, string(run[j:j+2]))
			}
			// Emit single characters so single-character CJK queries still match.
			for j := 0; j < len(run); j++ {
				tokens = append(tokens, string(run[j]))
			}

		case isWordRune(r):
			var b strings.Builder
			for i < len(runes) && isWordRune(runes[i]) {
				b.WriteRune(unicode.ToLower(runes[i]))
				i++
			}
			if b.Len() > 0 {
				tokens = append(tokens, b.String())
			}

		default:
			i++
		}
	}

	return strings.Join(tokens, " ")
}

// ExtractQueryTerms extracts deduplicated normalized search terms from raw text:
// lowercased non-Han words/numbers, overlapping bigrams for CJK Han runs of length >= 2,
// and single characters for isolated 1-character CJK Han runs.
func ExtractQueryTerms(text string) []string {
	if text == "" {
		return nil
	}

	runes := []rune(text)
	seen := make(map[string]struct{}, len(runes))
	terms := make([]string, 0, 16)

	addTerm := func(tok string) {
		if tok == "" {
			return
		}
		if _, exists := seen[tok]; exists {
			return
		}
		seen[tok] = struct{}{}
		terms = append(terms, tok)
	}

	i := 0
	for i < len(runes) {
		r := runes[i]
		switch {
		case isHan(r):
			start := i
			for i < len(runes) && isHan(runes[i]) {
				i++
			}
			run := runes[start:i]
			if len(run) == 1 {
				addTerm(string(run[0]))
			} else {
				for j := 0; j < len(run)-1; j++ {
					addTerm(string(run[j : j+2]))
				}
			}

		case isWordRune(r):
			var b strings.Builder
			for i < len(runes) && isWordRune(runes[i]) {
				b.WriteRune(unicode.ToLower(runes[i]))
				i++
			}
			addTerm(b.String())

		default:
			i++
		}
	}

	return terms
}

// BuildFTSQuery converts a raw user query into a safe SQLite FTS5 MATCH expression.
// All extracted tokens are double-quoted so punctuation and FTS5 operators
// (-, *, ", :, NOT, AND, OR, NEAR, parentheses) can never trigger FTS5 syntax errors.
// Returns an empty string if the input contains no searchable tokens.
func BuildFTSQuery(userQuery string) string {
	terms := ExtractQueryTerms(userQuery)
	if len(terms) == 0 {
		return ""
	}
	if len(terms) > maxFTSQueryTerms {
		terms = terms[:maxFTSQueryTerms]
	}

	quoted := make([]string, len(terms))
	for i, tok := range terms {
		quoted[i] = quoteFTSToken(tok)
	}
	return strings.Join(quoted, " OR ")
}

func quoteFTSToken(tok string) string {
	return `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
}

func isHan(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

func isWordRune(r rune) bool {
	return !isHan(r) && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// EncodeVector serializes a float32 slice into a little-endian byte slice suitable for SQLite BLOB storage.
func EncodeVector(vec []float32) []byte {
	if len(vec) == 0 {
		return nil
	}
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:(i+1)*4], math.Float32bits(v))
	}
	return buf
}

// DecodeVector deserializes a little-endian float32 BLOB back into a float32 slice.
// Returns nil if b is empty or its byte length is not a multiple of 4.
func DecodeVector(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	n := len(b) / 4
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4 : (i+1)*4]))
	}
	return out
}

// CosineSimilarity computes the cosine similarity between two equal-length float32 vectors.
// Returns 0 for empty, zero-norm, mismatched-dimension, or non-finite inputs.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa := float64(a[i])
		fb := float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	sim := dot / (math.Sqrt(normA) * math.Sqrt(normB))
	if math.IsNaN(sim) || math.IsInf(sim, 0) {
		return 0
	}
	return sim
}
