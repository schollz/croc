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

func filterSecrets(secrets []string) []string {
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
	return filtered
}

func mergeSpans(spans []matchSpan) []matchSpan {
	if len(spans) <= 1 {
		return spans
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
	return merged
}

func conflictsWithPlaceholder(start, end int, placeholders []matchSpan) bool {
	idx := sort.Search(len(placeholders), func(i int) bool {
		return placeholders[i].end > start
	})
	for i := idx; i < len(placeholders) && placeholders[i].start < end; i++ {
		p := placeholders[i]
		// Only allow a match that strictly encloses a tracked placeholder.
		encloses := start <= p.start && p.end <= end && (start < p.start || p.end < end)
		if !encloses {
			return true
		}
	}
	return false
}

func redactWithPlaceholders(value string, secrets []string, protected []matchSpan) (string, []matchSpan) {
	if value == "" || len(secrets) == 0 {
		return value, protected
	}

	var spans []matchSpan
	for _, secret := range secrets {
		offset := 0
		for offset <= len(value)-len(secret) {
			idx := strings.Index(value[offset:], secret)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(secret)
			if len(protected) == 0 || !conflictsWithPlaceholder(start, end, protected) {
				spans = append(spans, matchSpan{start: start, end: end})
			}
			offset = start + 1
		}
	}
	if len(spans) == 0 {
		return value, protected
	}

	merged := mergeSpans(spans)

	var builder strings.Builder
	builder.Grow(len(value))
	outPlaceholders := make([]matchSpan, 0, len(merged)+len(protected))
	cursor := 0
	pIdx := 0
	for _, span := range merged {
		for pIdx < len(protected) && protected[pIdx].end <= span.start {
			p := protected[pIdx]
			shift := builder.Len() - cursor
			outPlaceholders = append(outPlaceholders, matchSpan{start: p.start + shift, end: p.end + shift})
			pIdx++
		}
		builder.WriteString(value[cursor:span.start])
		repStart := builder.Len()
		builder.WriteString(replacement)
		outPlaceholders = append(outPlaceholders, matchSpan{start: repStart, end: builder.Len()})
		cursor = span.end
		for pIdx < len(protected) && protected[pIdx].end <= span.end {
			pIdx++
		}
	}
	for pIdx < len(protected) {
		p := protected[pIdx]
		shift := builder.Len() - cursor
		outPlaceholders = append(outPlaceholders, matchSpan{start: p.start + shift, end: p.end + shift})
		pIdx++
	}
	builder.WriteString(value[cursor:])
	return builder.String(), outPlaceholders
}

// String replaces all occurrences of each non-empty secret in a single pass.
// Overlapping matches are merged before building the output so a shorter match
// starting earlier cannot expose the remainder of a longer secret.
func String(value string, secrets ...string) string {
	if value == "" {
		return value
	}
	filtered := filterSecrets(secrets)
	if len(filtered) == 0 {
		return value
	}
	text, _ := redactWithPlaceholders(value, filtered, nil)
	return text
}

type sanitizedError struct {
	err          error
	text         string
	secrets      []string
	placeholders []matchSpan
}

func (e sanitizedError) Error() string { return e.text }
func (e sanitizedError) Unwrap() error { return e.err }

func collectSanitized(err error, out *[]sanitizedError) {
	if err == nil {
		return
	}
	if se, ok := err.(sanitizedError); ok {
		*out = append(*out, se)
		return
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		collectSanitized(u.Unwrap(), out)
	case interface{ Unwrap() []error }:
		for _, child := range u.Unwrap() {
			collectSanitized(child, out)
		}
	}
}

func inheritedPlaceholders(err error, text string) []matchSpan {
	var children []sanitizedError
	collectSanitized(err, &children)
	if len(children) == 0 {
		return nil
	}
	var spans []matchSpan
	for _, se := range children {
		if se.text == "" || len(se.placeholders) == 0 {
			continue
		}
		offset := 0
		for offset <= len(text)-len(se.text) {
			idx := strings.Index(text[offset:], se.text)
			if idx < 0 {
				break
			}
			pos := offset + idx
			for _, p := range se.placeholders {
				spans = append(spans, matchSpan{start: pos + p.start, end: pos + p.end})
			}
			offset = pos + len(se.text)
		}
	}
	return mergeSpans(spans)
}

// Error redacts an error's display text without losing its wrapped identity.
// Calling Error again on an already-sanitized error re-applies the combined
// secrets to its underlying error in a single pass, and calling Error on a
// wrapper around sanitized errors protects the placeholder spans emitted by
// those earlier passes without treating literal "[REDACTED]" text in raw input
// as already redacted.
func Error(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	filtered := filterSecrets(secrets)
	if len(filtered) == 0 {
		return err
	}

	if se, ok := err.(sanitizedError); ok {
		combined := filterSecrets(append(append([]string(nil), se.secrets...), filtered...))
		if len(combined) == len(se.secrets) {
			return se
		}
		baseText := se.err.Error()
		protected := inheritedPlaceholders(se.err, baseText)
		text, placeholders := redactWithPlaceholders(baseText, combined, protected)
		return sanitizedError{
			err:          se.err,
			text:         text,
			secrets:      combined,
			placeholders: placeholders,
		}
	}

	raw := err.Error()
	protected := inheritedPlaceholders(err, raw)
	text, placeholders := redactWithPlaceholders(raw, filtered, protected)
	if text == raw {
		return err
	}
	return sanitizedError{
		err:          err,
		text:         text,
		secrets:      filtered,
		placeholders: placeholders,
	}
}
