// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/go-github/v63/github"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const (
	// maxLineComments is the most line comments attached to one review.
	// Further findings are listed in the review body.
	maxLineComments = 50
	// diffPageSize and maxDiffPages limit how much of the pull request's file
	// list is read. Findings in files beyond that are listed in the review body.
	diffPageSize = 100
	maxDiffPages = 10
	// maxProblemsListed is the most invalid items described in the review body.
	maxProblemsListed = 10
)

// lineComment is one item of the rule output in the "minder" format:
// {"file": "go.mod", "line": 12, "end_line": 14, "message": "...", "suggestion": "..."}
type lineComment struct {
	File    string
	Line    int
	EndLine int // equal to Line for a single-line comment
	Message string
	// Suggestion replaces lines Line..EndLine. nil means no suggestion; an
	// empty string deletes the lines.
	Suggestion *string
}

// parsedLineComments is the result of reading line comments from the rule output.
type parsedLineComments struct {
	items []lineComment
	// problems describes items, or the whole value, that could not be used.
	problems []string
}

// parseLineComments reads the list under key in the rule's output. Invalid
// items are skipped and described in problems; parsing never fails.
func parseLineComments(output any, key string) *parsedLineComments {
	result := &parsedLineComments{}
	if output == nil {
		return result
	}

	// Rego returns numbers as json.Number, other evaluators may use float64 or
	// int: round-trip through JSON so that they all look the same.
	normalised, err := normaliseJSON(output)
	if err != nil {
		result.problems = append(result.problems, fmt.Sprintf("the rule output can't be read: %v", err))
		return result
	}
	obj, ok := normalised.(map[string]any)
	if !ok {
		result.problems = append(result.problems,
			fmt.Sprintf("the rule output is not an object, so %q can't be read from it", key))
		return result
	}
	value, ok := obj[key]
	if !ok || value == nil {
		return result
	}
	list, ok := value.([]any)
	if !ok {
		result.problems = append(result.problems, fmt.Sprintf("%q in the rule output is not a list", key))
		return result
	}

	for i, raw := range list {
		item, err := parseLineComment(raw)
		if err != nil {
			result.problems = append(result.problems, fmt.Sprintf("%s[%d]: %v", key, i, err))
			continue
		}
		result.items = append(result.items, item)
	}
	return result
}

func normaliseJSON(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseLineComment(raw any) (lineComment, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return lineComment{}, errors.New("not an object")
	}

	var item lineComment
	var err error
	if item.File, err = requiredString(obj, "file"); err != nil {
		return lineComment{}, err
	}
	if item.Message, err = requiredString(obj, "message"); err != nil {
		return lineComment{}, err
	}
	if item.Line, err = lineNumber(obj, "line"); err != nil {
		return lineComment{}, err
	}
	item.EndLine = item.Line
	if v, ok := obj["end_line"]; ok && v != nil {
		if item.EndLine, err = lineNumber(obj, "end_line"); err != nil {
			return lineComment{}, err
		}
		if item.EndLine < item.Line {
			return lineComment{}, fmt.Errorf("\"end_line\" (%d) is before \"line\" (%d)", item.EndLine, item.Line)
		}
	}
	if v, ok := obj["suggestion"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return lineComment{}, errors.New("\"suggestion\" must be a string")
		}
		item.Suggestion = &s
	}
	if len(commentBody(item)) > PrCommentMaxLength {
		return lineComment{}, fmt.Errorf("the comment is longer than %d characters", PrCommentMaxLength)
	}
	return item, nil
}

func requiredString(obj map[string]any, field string) (string, error) {
	s, ok := obj[field].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%q must be a non-empty string", field)
	}
	return s, nil
}

func lineNumber(obj map[string]any, field string) (int, error) {
	num, ok := obj[field].(json.Number)
	if !ok {
		return 0, fmt.Errorf("%q must be a positive integer", field)
	}
	n, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil || n < 1 || n > math.MaxInt32 {
		return 0, fmt.Errorf("%q must be a positive integer, got %s", field, num)
	}
	return int(n), nil
}

// lineRange is an inclusive range of line numbers on the new (RIGHT) side of a diff.
type lineRange struct {
	start, end int
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// rightSideRanges returns the new-side line ranges of the hunks in a patch.
// These are the lines GitHub accepts line comments on.
func rightSideRanges(patch string) []lineRange {
	var ranges []lineRange
	for _, line := range strings.Split(patch, "\n") {
		m := hunkHeader.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		count := 1
		if m[2] != "" {
			if count, err = strconv.Atoi(m[2]); err != nil {
				continue
			}
		}
		if count > 0 {
			ranges = append(ranges, lineRange{start: start, end: start + count - 1})
		}
	}
	return ranges
}

// prDiff holds the commentable lines of a pull request.
type prDiff struct {
	files map[string][]lineRange
	// complete is false when the pull request has more files than were read.
	complete bool
}

// contains reports whether all of the comment's lines are in one hunk.
func (d *prDiff) contains(c lineComment) bool {
	for _, r := range d.files[c.File] {
		if r.start <= c.Line && c.EndLine <= r.end {
			return true
		}
	}
	return false
}

// fetchDiff reads the pull request's changed files, at most maxDiffPages pages.
func fetchDiff(ctx context.Context, gh provifv1.ReviewPublisher, owner, repo string, number int) (*prDiff, error) {
	diff := &prDiff{files: map[string][]lineRange{}}
	for page := 1; page <= maxDiffPages; page++ {
		files, resp, err := gh.ListFiles(ctx, owner, repo, number, diffPageSize, page)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.GetStatus() == "removed" {
				continue
			}
			diff.files[f.GetFilename()] = rightSideRanges(f.GetPatch())
		}
		if resp == nil || resp.NextPage == 0 {
			diff.complete = true
			return diff, nil
		}
	}
	return diff, nil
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

// codeFence returns a backtick fence longer than any backtick run in s.
func codeFence(s string) string {
	return strings.Repeat("`", max(3, longestBacktickRun(s)+1))
}

// codeSpan returns s as a Markdown inline code span, delimited by a backtick
// run longer than any in s. It pads s with spaces when they would otherwise
// be lost or a backtick in s would join the delimiter.
func codeSpan(s string) string {
	ticks := strings.Repeat("`", longestBacktickRun(s)+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") ||
		(strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ")) {
		s = " " + s + " "
	}
	return ticks + s + ticks
}

func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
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

// lineCommentPlan says which findings become line comments and which are
// listed in the review body, and why.
type lineCommentPlan struct {
	inline   []lineComment
	outside  []lineComment // not in the diff
	overflow []lineComment // in the diff, but over maxLineComments
	// unlisted is a note about findings that are all listed in the body
	// because line comments couldn't be used at all.
	unlisted string
	// partialDiff is set when only part of the pull request's files were read.
	partialDiff bool
	problems    []string
}

// planLineComments splits the findings using the pull request's diff.
func planLineComments(parsed *parsedLineComments, diff *prDiff) *lineCommentPlan {
	plan := &lineCommentPlan{problems: parsed.problems, partialDiff: !diff.complete}
	for _, item := range parsed.items {
		switch {
		case !diff.contains(item):
			plan.outside = append(plan.outside, item)
		case len(plan.inline) < maxLineComments:
			plan.inline = append(plan.inline, item)
		default:
			plan.overflow = append(plan.overflow, item)
		}
	}
	return plan
}

// planWithoutLineComments lists every finding in the review body.
func planWithoutLineComments(parsed *parsedLineComments, reason string) *lineCommentPlan {
	return &lineCommentPlan{
		outside:  parsed.items,
		unlisted: reason,
		problems: parsed.problems,
	}
}

// drafts returns the review comments to attach.
func (p *lineCommentPlan) drafts() []*github.DraftReviewComment {
	drafts := make([]*github.DraftReviewComment, 0, len(p.inline))
	for _, c := range p.inline {
		drafts = append(drafts, draftComment(c))
	}
	return drafts
}

// bodyNotes returns markdown for the review body describing findings that
// aren't line comments and invalid items, using at most budget characters.
func (p *lineCommentPlan) bodyNotes(budget int) string {
	var sections []string
	if len(p.outside) > 0 {
		intro := "These findings are outside this pull request's diff, so they can't be shown as line comments:"
		if p.unlisted != "" {
			intro = p.unlisted
		} else if p.partialDiff {
			intro = fmt.Sprintf("These findings are outside this pull request's diff, or in files after the first %d "+
				"changed files, which are the only ones checked:", diffPageSize*maxDiffPages)
		}
		sections = append(sections, intro+"\n\n"+listFindings(p.outside))
	}
	if len(p.overflow) > 0 {
		sections = append(sections, fmt.Sprintf("Only the first %d findings are shown as line comments. "+
			"The other %d are:\n\n%s", maxLineComments, len(p.overflow), listFindings(p.overflow)))
	}
	if len(p.problems) > 0 {
		sections = append(sections, fmt.Sprintf("%d line comment(s) from the rule output were skipped because "+
			"they are invalid:\n\n%s", len(p.problems), listProblems(p.problems)))
	}
	if len(sections) == 0 {
		return ""
	}
	notes := "\n\n" + strings.Join(sections, "\n\n")
	if len(notes) <= budget {
		return notes
	}
	const truncated = "\n\n_The rest of the findings don't fit in this review._"
	if budget <= len(truncated) {
		return ""
	}
	// Cut before a line that starts a list item or section. The other lines,
	// including a suggestion's code fence, are indented or empty, so no item is
	// left half-written and no fence is left open.
	cut := budget - len(truncated)
	for cut > 0 && (notes[cut-1] != '\n' || notes[cut] == ' ' || notes[cut] == '\n') {
		cut--
	}
	return strings.TrimRight(notes[:cut], "\n") + truncated
}

func listFindings(items []lineComment) string {
	var b strings.Builder
	for i, c := range items {
		if i > 0 {
			b.WriteString("\n")
		}
		lines := fmt.Sprintf("line %d", c.Line)
		if c.EndLine > c.Line {
			lines = fmt.Sprintf("lines %d-%d", c.Line, c.EndLine)
		}
		fmt.Fprintf(&b, "- %s %s: %s", codeSpan(noHTMLComments(c.File)), lines,
			indent(noHTMLComments(noMentions(c.Message))))
		if c.Suggestion != nil {
			if *c.Suggestion == "" {
				b.WriteString("\n\n  Suggested change: delete these lines.")
			} else {
				fence := codeFence(*c.Suggestion)
				fmt.Fprintf(&b, "\n\n  Suggested change:\n\n  %s\n  %s\n  %s", fence,
					indent(noHTMLComments(strings.TrimSuffix(*c.Suggestion, "\n"))), fence)
			}
		}
	}
	return b.String()
}

func listProblems(problems []string) string {
	var b strings.Builder
	for i, p := range problems {
		if i == maxProblemsListed {
			fmt.Fprintf(&b, "\n- ...and %d more", len(problems)-maxProblemsListed)
			break
		}
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "- %s", indent(noHTMLComments(p)))
	}
	return b.String()
}

// indent indents continuation lines so that they stay in their list item.
func indent(s string) string {
	return strings.ReplaceAll(s, "\n", "\n  ")
}

// noHTMLComments stops rule output from adding HTML comments to the review
// body, where Minder keeps the marker it finds its own reviews by.
func noHTMLComments(s string) string {
	return strings.ReplaceAll(s, "<!--", "&lt;!--")
}

// isUnprocessable reports whether GitHub rejected a request as invalid, which
// it does for a whole review when one of its line comments can't be placed.
func isUnprocessable(err error) bool {
	var ghErr *github.ErrorResponse
	return errors.As(err, &ghErr) && ghErr.Response != nil &&
		ghErr.Response.StatusCode == http.StatusUnprocessableEntity
}
