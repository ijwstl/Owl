package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// MinIntervalSec is the minimum permitted interval in seconds for interval-based schedules.
	MinIntervalSec = 60

	maxCronSearchYears = 4
)

// CronSpec is a compiled 5-field standard cron specification (min hour dom month dow).
type CronSpec struct {
	raw         string
	minutes     uint64 // bits 0..59
	hours       uint32 // bits 0..23
	dom         uint32 // bits 1..31
	months      uint16 // bits 1..12
	dow         uint8  // bits 0..6 (Sunday=0)
	domWildcard bool
	dowWildcard bool
}

// String returns the original trimmed cron expression.
func (c *CronSpec) String() string {
	if c == nil {
		return ""
	}
	return c.raw
}

// ParseCron parses a standard 5-field cron expression ("min hour dom month dow")
// or one of the supported aliases (@hourly, @daily, @midnight, @weekly, @monthly).
// Each field supports "*", "*/n", "a-b", "a-b/n", "a/n", and comma-separated lists.
// Day-of-week accepts both 0 and 7 for Sunday.
func ParseCron(expr string) (*CronSpec, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, errors.New("schedule: cron expression must not be empty")
	}

	normalized := trimmed
	if strings.HasPrefix(normalized, "@") {
		switch strings.ToLower(normalized) {
		case "@hourly":
			normalized = "0 * * * *"
		case "@daily", "@midnight":
			normalized = "0 0 * * *"
		case "@weekly":
			normalized = "0 0 * * 0"
		case "@monthly":
			normalized = "0 0 1 * *"
		default:
			return nil, fmt.Errorf("schedule: unsupported cron alias %q", trimmed)
		}
	}

	fields := strings.Fields(normalized)
	if len(fields) != 5 {
		return nil, fmt.Errorf("schedule: cron expression %q must have exactly 5 fields (got %d)", trimmed, len(fields))
	}

	minBits, err := parseCronField(fields[0], 0, 59, false)
	if err != nil {
		return nil, fmt.Errorf("schedule: invalid minute field %q: %w", fields[0], err)
	}
	hourBits, err := parseCronField(fields[1], 0, 23, false)
	if err != nil {
		return nil, fmt.Errorf("schedule: invalid hour field %q: %w", fields[1], err)
	}
	domBits, err := parseCronField(fields[2], 1, 31, false)
	if err != nil {
		return nil, fmt.Errorf("schedule: invalid day-of-month field %q: %w", fields[2], err)
	}
	monthBits, err := parseCronField(fields[3], 1, 12, false)
	if err != nil {
		return nil, fmt.Errorf("schedule: invalid month field %q: %w", fields[3], err)
	}
	dowBits, err := parseCronField(fields[4], 0, 7, true)
	if err != nil {
		return nil, fmt.Errorf("schedule: invalid day-of-week field %q: %w", fields[4], err)
	}

	return &CronSpec{
		raw:         trimmed,
		minutes:     minBits,
		hours:       uint32(hourBits),
		dom:         uint32(domBits),
		months:      uint16(monthBits),
		dow:         uint8(dowBits),
		domWildcard: fields[2] == "*",
		dowWildcard: fields[4] == "*",
	}, nil
}

func parseCronField(field string, minVal, maxVal int, isDOW bool) (uint64, error) {
	if field == "" {
		return 0, errors.New("empty field")
	}

	var bits uint64
	segments := strings.Split(field, ",")
	for _, seg := range segments {
		if seg == "" {
			return 0, errors.New("empty list item")
		}

		step := 1
		base := seg
		if strings.Contains(seg, "/") {
			parts := strings.Split(seg, "/")
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				return 0, fmt.Errorf("malformed step syntax %q", seg)
			}
			base = parts[0]
			parsedStep, err := parseStrictUint(parts[1])
			if err != nil || parsedStep <= 0 {
				return 0, fmt.Errorf("step must be a positive integer in %q", seg)
			}
			step = parsedStep
		}

		var start, end int
		switch {
		case base == "*":
			start = minVal
			end = maxVal
			if isDOW {
				// Wildcard covers Sunday(0)..Saturday(6); avoid double-counting 7.
				end = 6
			}
		case strings.Contains(base, "-"):
			bounds := strings.Split(base, "-")
			if len(bounds) != 2 || bounds[0] == "" || bounds[1] == "" {
				return 0, fmt.Errorf("malformed range %q", base)
			}
			var err error
			start, err = parseStrictUint(bounds[0])
			if err != nil {
				return 0, fmt.Errorf("invalid range start %q", bounds[0])
			}
			end, err = parseStrictUint(bounds[1])
			if err != nil {
				return 0, fmt.Errorf("invalid range end %q", bounds[1])
			}
			if start < minVal || end > maxVal || start > end {
				return 0, fmt.Errorf("range %d-%d out of bounds [%d, %d]", start, end, minVal, maxVal)
			}
		default:
			v, err := parseStrictUint(base)
			if err != nil {
				return 0, fmt.Errorf("invalid integer %q", base)
			}
			if v < minVal || v > maxVal {
				return 0, fmt.Errorf("value %d out of bounds [%d, %d]", v, minVal, maxVal)
			}
			start = v
			if strings.Contains(seg, "/") {
				end = maxVal
				if isDOW && v <= 6 {
					end = 6
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			bitPos := v
			if isDOW && bitPos == 7 {
				bitPos = 0
			}
			bits |= uint64(1) << uint(bitPos)
		}
	}

	if bits == 0 {
		return 0, errors.New("field matched no values")
	}
	return bits, nil
}

func parseStrictUint(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit character in %q", s)
		}
	}
	return strconv.Atoi(s)
}

func (c *CronSpec) matchesMonth(m time.Month) bool {
	return c.months&(uint16(1)<<uint(m)) != 0
}

func (c *CronSpec) matchesDay(t time.Time) bool {
	domMatch := c.dom&(uint32(1)<<uint(t.Day())) != 0
	dowMatch := c.dow&(uint8(1)<<uint(t.Weekday())) != 0

	switch {
	case c.domWildcard && c.dowWildcard:
		return true
	case c.domWildcard:
		return dowMatch
	case c.dowWildcard:
		return domMatch
	default:
		// Standard Vixie cron: when both DOM and DOW are explicitly restricted, either matches.
		return domMatch || dowMatch
	}
}

func (c *CronSpec) matchesHour(h int) bool {
	return c.hours&(uint32(1)<<uint(h)) != 0
}

func (c *CronSpec) matchesMinute(m int) bool {
	return c.minutes&(uint64(1)<<uint(m)) != 0
}

// Next calculates the earliest fire time strictly after `after` in `after.Location()`,
// searching forward efficiently up to 4 years.
func (c *CronSpec) Next(after time.Time) (time.Time, error) {
	if c == nil {
		return time.Time{}, errors.New("schedule: nil CronSpec")
	}
	loc := after.Location()
	if loc == nil {
		loc = time.UTC
	}
	after = after.In(loc)

	// Start at the next whole-minute boundary strictly after `after` using elapsed duration
	// arithmetic so DST fallback transitions never jump backwards.
	delta := time.Minute - time.Duration(after.Second())*time.Second - time.Duration(after.Nanosecond())
	t := after.Add(delta)
	limit := after.AddDate(maxCronSearchYears, 0, 0)

	for !t.After(limit) {
		if !c.matchesMonth(t.Month()) {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !c.matchesDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !c.matchesHour(t.Hour()) {
			t = t.Add(time.Duration(60-t.Minute()) * time.Minute)
			continue
		}
		if !c.matchesMinute(t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}

	return time.Time{}, fmt.Errorf("schedule: cron %q has no fire time within %d years", c.raw, maxCronSearchYears)
}

// ComputeNextRun validates the schedule definition and computes the next Unix timestamp
// in milliseconds strictly after `now`.
//   - kind == "cron": validates cronExpr and computes next fire in tz (or now.Location() if empty).
//   - kind == "interval": requires intervalSec >= 60, returns now.UnixMilli() + intervalSec*1000.
//   - kind == "once": requires runAtMs > 0; returns 0 if runAtMs <= now.UnixMilli().
func ComputeNextRun(kind, cronExpr string, intervalSec int, runAtMs int64, tz string, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now()
	}

	tz = strings.TrimSpace(tz)
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	if tz != "" {
		loaded, err := time.LoadLocation(tz)
		if err != nil {
			return 0, fmt.Errorf("schedule: invalid timezone %q: %w", tz, err)
		}
		loc = loaded
	}

	switch strings.TrimSpace(kind) {
	case KindCron:
		spec, err := ParseCron(cronExpr)
		if err != nil {
			return 0, err
		}
		next, err := spec.Next(now.In(loc))
		if err != nil {
			return 0, err
		}
		return next.UnixMilli(), nil

	case KindInterval:
		if intervalSec < MinIntervalSec {
			return 0, fmt.Errorf("schedule: interval_sec must be at least %d seconds (got %d)", MinIntervalSec, intervalSec)
		}
		return now.UnixMilli() + int64(intervalSec)*1000, nil

	case KindOnce:
		if runAtMs <= 0 {
			return 0, errors.New("schedule: run_at must be a positive Unix millisecond timestamp for once tasks")
		}
		if runAtMs <= now.UnixMilli() {
			return 0, nil
		}
		return runAtMs, nil

	default:
		return 0, fmt.Errorf("schedule: invalid kind %q (expected cron, interval, or once)", kind)
	}
}
