// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/google/go-github/v63/github"
)

const (
	// maxLineComments is the most line comments attached to one review. Items
	// after the first maxLineComments in the rule output are not read.
	maxLineComments = 50
	// maxLineCommentLength limits a line comment's message plus suggestion, so
	// that all of the findings fit in one notice if GitHub rejects them.
	maxLineCommentLength = 1024
	// maxProblemsListed is the most invalid items described in a notice.
	maxProblemsListed = 10
)

// lineComment is one item of the rule output in the "minder" format:
// {"file": "go.mod", "line": 12, "end_line": 14, "message": "...", "suggestion": "..."}
type lineComment struct {
	File    string `mapstructure:"file"`
	Line    int    `mapstructure:"line"`
	EndLine int    `mapstructure:"end_line"` // equal to Line for a single-line comment
	Message string `mapstructure:"message"`
	// Suggestion replaces lines Line..EndLine. nil means no suggestion; an
	// empty string deletes the lines.
	Suggestion *string `mapstructure:"suggestion"`
}

// parsedLineComments is the result of reading line comments from the rule output.
type parsedLineComments struct {
	items []lineComment
	// problems describes items, or the whole value, that could not be used.
	problems []string
	// omitted is how many items after the first maxLineComments were not read.
	omitted int
}

// parseLineComments reads the list under key in the rule's output, which must
// use the types Rego returns: map[string]any, []any, and json.Number for
// numbers. Invalid items are skipped and described in problems. Only the first
// maxLineComments items are read; the rest are counted in omitted.
func parseLineComments(output any, key string) *parsedLineComments {
	obj, ok := output.(map[string]any)
	if !ok {
		return &parsedLineComments{problems: []string{
			fmt.Sprintf("the rule output is not an object, so %q can't be read from it", key)}}
	}
	value, ok := obj[key]
	if !ok {
		return &parsedLineComments{problems: []string{fmt.Sprintf("%q is missing from the rule output", key)}}
	}
	if value == nil {
		return &parsedLineComments{}
	}
	list, ok := value.([]any)
	if !ok {
		return &parsedLineComments{problems: []string{fmt.Sprintf("%q in the rule output is not a list", key)}}
	}

	result := &parsedLineComments{}
	for i, raw := range list {
		if i >= maxLineComments {
			result.omitted = len(list) - i
			break
		}
		item, err := parseLineComment(raw)
		if err != nil {
			result.problems = append(result.problems, fmt.Sprintf("%s[%d]: %v", key, i, err))
			continue
		}
		result.items = append(result.items, item)
	}
	return result
}

func parseLineComment(raw any) (lineComment, error) {
	var item lineComment
	if err := mapstructure.Decode(raw, &item); err != nil {
		// Drop mapstructure's "decoding failed..." preamble, keeping the
		// errors for each field.
		return lineComment{}, cmp.Or(errors.Unwrap(err), err)
	}
	switch {
	case strings.TrimSpace(item.File) == "":
		return lineComment{}, errors.New(`"file" is required`)
	case item.Line < 1:
		return lineComment{}, errors.New(`"line" must be a positive integer`)
	case strings.TrimSpace(item.Message) == "":
		return lineComment{}, errors.New(`"message" is required`)
	}
	item.EndLine = cmp.Or(item.EndLine, item.Line)
	if item.EndLine < item.Line {
		return lineComment{}, fmt.Errorf(`"end_line" (%d) is before "line" (%d)`, item.EndLine, item.Line)
	}
	length := len(item.Message)
	if item.Suggestion != nil {
		length += len(*item.Suggestion)
	}
	if length > maxLineCommentLength {
		return lineComment{}, fmt.Errorf("the message and suggestion are longer than %d characters",
			maxLineCommentLength)
	}
	return item, nil
}

// commentBody is the line comment's text: the message, plus a suggestion block.
func commentBody(c lineComment) string {
	if c.Suggestion == nil {
		return noMentions(c.Message)
	}
	fence := codeFence(*c.Suggestion)
	var b strings.Builder
	b.WriteString(noMentions(c.Message))
	b.WriteString("\n\n")
	b.WriteString(fence)
	b.WriteString("suggestion\n")
	if *c.Suggestion != "" {
		b.WriteString(strings.TrimSuffix(*c.Suggestion, "\n"))
		b.WriteString("\n")
	}
	b.WriteString(fence)
	return b.String()
}

// codeFence returns a backtick fence longer than any backtick run in s, so
// that a fence inside s doesn't end the block early.
func codeFence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// mentionRe matches an @ that starts a GitHub mention, such as @user or
// @org/team: one followed by a letter or digit, at the start of the text or
// after a character that can't be part of an email address's local part.
var mentionRe = regexp.MustCompile(`(^|[^\p{L}\p{N}_.+-])@([\p{L}\p{N}])`)

// noMentions stops text from the rule output, which can come from the pull
// request, from notifying people: it puts a zero-width joiner after each @
// that starts a mention.
func noMentions(s string) string {
	return mentionRe.ReplaceAllString(s, "${1}@\u200d${2}")
}

// draftComment turns a line comment into a review comment on the new side of the diff.
func draftComment(c lineComment) *github.DraftReviewComment {
	dc := &github.DraftReviewComment{
		Path: github.String(c.File),
		Body: github.String(commentBody(c)),
		Line: github.Int(c.EndLine),
		Side: github.String("RIGHT"),
	}
	if c.EndLine > c.Line {
		dc.StartLine = github.Int(c.Line)
		dc.StartSide = github.String("RIGHT")
	}
	return dc
}

// notice is the text of a pull request comment about findings that didn't
// become line comments: all of them if GitHub rejected them with rejectErr,
// the ones over the limit, and invalid items. It is empty when there is
// nothing to report.
func (p *parsedLineComments) notice(ruleName string, rejectErr error) string {
	if rejectErr == nil && p.omitted == 0 && len(p.problems) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Minder couldn't add all of the line comments for rule `%s`.", ruleName)
	if rejectErr != nil {
		fence := codeFence(rejectErr.Error())
		fmt.Fprintf(&b, "\n\nGitHub rejected the line comments, so the review was posted without them. "+
			"GitHub's error:\n\n%s\n%s\n%s\n\nThe findings were:\n", fence, rejectErr, fence)
		for _, c := range p.items {
			lines := fmt.Sprintf("line %d", c.Line)
			if c.EndLine > c.Line {
				lines = fmt.Sprintf("lines %d-%d", c.Line, c.EndLine)
			}
			fmt.Fprintf(&b, "\n- `%s` %s: %s", strings.ReplaceAll(c.File, "`", ""), lines,
				strings.ReplaceAll(c.Message, "\n", "\n  "))
		}
	}
	if p.omitted > 0 {
		fmt.Fprintf(&b, "\n\nOnly the first %d findings are added as line comments; %d more weren't added.",
			maxLineComments, p.omitted)
	}
	if len(p.problems) > 0 {
		fmt.Fprintf(&b, "\n\n%d item(s) in the rule output were skipped because they are invalid:\n",
			len(p.problems))
		for _, problem := range p.problems[:min(len(p.problems), maxProblemsListed)] {
			fmt.Fprintf(&b, "\n- %s", strings.ReplaceAll(problem, "\n", " "))
		}
		if len(p.problems) > maxProblemsListed {
			fmt.Fprintf(&b, "\n- ...and %d more", len(p.problems)-maxProblemsListed)
		}
	}
	body := noMentions(b.String())
	if len(body) > PrCommentMaxLength {
		// Only possible with very long file names or error messages.
		const truncated = "\n\n_The rest doesn't fit in this comment._"
		body = strings.ToValidUTF8(body[:PrCommentMaxLength-len(truncated)], "") + truncated
	}
	return body
}

// isUnprocessable reports whether GitHub rejected a request as invalid, which
// it does for a whole review when one of its line comments can't be placed.
func isUnprocessable(err error) bool {
	var ghErr *github.ErrorResponse
	return errors.As(err, &ghErr) && ghErr.Response != nil &&
		ghErr.Response.StatusCode == http.StatusUnprocessableEntity
}
