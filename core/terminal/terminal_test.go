package terminal

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestStreamDecoder_UTF8SplitAndWindowsGBK(t *testing.T) {
	// 1. Split a 3-byte Chinese UTF-8 character across chunk boundaries.
	orig := "你好，Owl 终端测试！"
	raw := []byte(orig)
	dec := &StreamDecoder{}
	var rebuilt strings.Builder
	for i := 0; i < len(raw); i += 2 {
		end := i + 2
		if end > len(raw) {
			end = len(raw)
		}
		rebuilt.WriteString(dec.Decode(raw[i:end]))
	}
	rebuilt.WriteString(dec.Flush())
	if rebuilt.String() != orig {
		t.Fatalf("split UTF-8 mismatch: got %q, want %q", rebuilt.String(), orig)
	}

	// 2. Simulate legacy Windows CP936 / GBK output (e.g. ping.exe / ipconfig.exe).
	gbkMsg := "正在 Ping 192.168.1.1 具有 32 字节的数据:\r\n来自 192.168.1.1 的回复: 字节=32 时间=1ms TTL=64\r\n"
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(gbkMsg))
	if err != nil {
		t.Fatalf("encode gbk fixture: %v", err)
	}
	dec2 := &StreamDecoder{}
	decoded := dec2.Decode(gbkBytes)
	if decoded != gbkMsg {
		t.Fatalf("GBK fallback decode mismatch: got %q, want %q", decoded, gbkMsg)
	}
}

func TestManager_CreateMultipleTerminalsAndChineseIO(t *testing.T) {
	mgr := NewManager()
	defer func() { _ = mgr.Close() }()

	dirA := t.TempDir()
	dirB := t.TempDir()

	var (
		mu     sync.Mutex
		output = make(map[string]*strings.Builder)
	)
	mgr.SetOutputHandler(func(p OutputPayload) {
		mu.Lock()
		sb, ok := output[p.TerminalID]
		if !ok {
			sb = &strings.Builder{}
			output[p.TerminalID] = sb
		}
		sb.WriteString(p.Chunk)
		mu.Unlock()
	})

	metaA, err := mgr.Create(CreateInput{Cwd: dirA, Title: "A"})
	if err != nil {
		t.Fatalf("Create A: %v", err)
	}
	metaB, err := mgr.Create(CreateInput{Cwd: dirB, Title: "B"})
	if err != nil {
		t.Fatalf("Create B: %v", err)
	}

	if list := mgr.List(false); len(list) != 2 {
		t.Fatalf("expected 2 terminals, got %d", len(list))
	}

	if err := mgr.Write(metaA.ID, "echo OWL_CN_你好世界 && pwd\n"); err != nil {
		t.Fatalf("Write A: %v", err)
	}
	if err := mgr.Write(metaB.ID, "pwd\n"); err != nil {
		t.Fatalf("Write B: %v", err)
	}

	wantBaseA := filepath.Base(dirA)
	wantBaseB := filepath.Base(dirB)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		outA := ""
		if sb := output[metaA.ID]; sb != nil {
			outA = sb.String()
		}
		outB := ""
		if sb := output[metaB.ID]; sb != nil {
			outB = sb.String()
		}
		mu.Unlock()
		if strings.Contains(outA, "OWL_CN_你好世界") && strings.Contains(outA, wantBaseA) && strings.Contains(outB, wantBaseB) {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	gotA, err := mgr.Get(metaA.ID)
	if err != nil {
		t.Fatalf("Get A: %v", err)
	}
	if !strings.Contains(gotA.Output, "OWL_CN_你好世界") || !strings.Contains(gotA.Output, wantBaseA) {
		t.Fatalf("terminal A missing expected output/cwd: %q", gotA.Output)
	}
	gotB, err := mgr.Get(metaB.ID)
	if err != nil {
		t.Fatalf("Get B: %v", err)
	}
	if !strings.Contains(gotB.Output, wantBaseB) {
		t.Fatalf("terminal B missing expected cwd %q: %q", wantBaseB, gotB.Output)
	}

	if err := mgr.CloseSession(metaA.ID); err != nil {
		t.Fatalf("CloseSession A: %v", err)
	}
	if list := mgr.List(false); len(list) != 1 {
		t.Fatalf("expected 1 terminal after closing A, got %d", len(list))
	}
}
