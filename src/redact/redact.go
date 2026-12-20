// Package redact removes exact secret values from diagnostic text while
// preserving error identity for errors.Is and errors.As callers.
package redact

import (
	"sort"
	"strings"
)

const replacement = "[REDACTED]"

type matchSpan struct {
	start int
	end   int
}

func placeholderSpans(value string) []matchSpan {
	var spans []matchSpan
	offset := 0
	for {
		idx := strings.Index(value[offset:], replacement)
		if idx < 0 {
			return spans
		}
		start := offset + idx
		spans = append(spans, matchSpan{start: start, end: start + len(replacement)})
		offset = start + len(replacement)
	}
}

func conflictsWithPlaceholder(start, end int, placeholders []matchSpan) bool {
	idx := sort.Search(len(placeholders), func(i int) bool {
		return placeholders[i].end > start
	})
	for i := idx; i < len(placeholders) && placeholders[i].start < end; i++ {
		p := placeholders[i]
		// Only allow a match that strictly encloses an existing placeholder (for
		// example a literal secret containing "[REDACTED]" plus extra characters).
		// Skip matches inside or partially crossing a placeholder edge so repeated
		// redaction stays idempotent and never corrupts "[REDACTED]".
		encloses := start <= p.start && p.end <= end && (start < p.start || p.end < end)
		if !encloses {
			return true
		}
	}
	return false
}

// String replaces all occurrences of each non-empty secret in a single pass.
// Overlapping matches are merged before building the output so a shorter match
// starting earlier cannot expose the remainder of a longer secret. Existing
// [REDACTED] placeholders are preserved so repeated redaction calls remain
// idempotent.
func String(value string, secrets ...string) string {
	if value == "" {
		return value
	}
	filtered := make([]string, 0, len(secrets))
	seen := make(map[string]struct{}, len(secrets))
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if _, exists := seen[secret]; exists {
			continue
		}
		seen[secret] = struct{}{}
		filtered = append(filtered, secret)
	}
	if len(filtered) == 0 {
		return value
	}

	placeholders := placeholderSpans(value)
	var spans []matchSpan
	for _, secret := range filtered {
		offset := 0
		for offset <= len(value)-len(secret) {
			idx := strings.Index(value[offset:], secret)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(secret)
			if len(placeholders) == 0 || !conflictsWithPlaceholder(start, end, placeholders) {
				spans = append(spans, matchSpan{start: start, end: end})
			}
			offset = start + 1
		}
	}
	if len(spans) == 0 {
		return value
	}

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end > spans[j].end
	})

	merged := spans[:0]
	for _, span := range spans {
		if len(merged) == 0 || span.start >= merged[len(merged)-1].end {
			merged = append(merged, span)
			continue
		}
		if span.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = span.end
		}
	}

	var builder strings.Builder
	builder.Grow(len(value))
	cursor := 0
	for _, span := range merged {
		builder.WriteString(value[cursor:span.start])
		builder.WriteString(replacement)
		cursor = span.end
	}
	builder.WriteString(value[cursor:])
	return builder.String()
}

type sanitizedError struct {
	err  error
	text string
}

func (e sanitizedError) Error() string { return e.text }
func (e sanitizedError) Unwrap() error { return e.err }

// Error redacts an error's display text without losing its wrapped identity.
func Error(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	text := String(err.Error(), secrets...)
	if text == err.Error() {
		return err
	}
	return sanitizedError{err: err, text: text}
}
