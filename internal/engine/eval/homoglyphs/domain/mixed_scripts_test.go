// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"context"
	"reflect"
	"sort"
	"testing"
)

func TestFindMixedScripts(t *testing.T) {
	t.Parallel()

	// Dummy script data
	mse := &MixedScriptsProcessor{
		runeToScript: map[rune]string{
			'A': "Latin",
			'o': "Latin",
			'Б': "Cyrillic",
			' ': "Common",
			'.': "Common",
		},
	}

	tests := []struct {
		description string
		line        string
		expected    []*Violation
	}{
		{
			description: "No mixed scripts",
			line:        "Hello World.",
			expected:    []*Violation{},
		},
		{
			description: "Mixed scripts in one word",
			line:        "Hello Бorld.",
			expected: []*Violation{
				{
					MixedScript: &MixedScriptInfo{
						Text:         "Бorld.",
						ScriptsFound: []string{"Cyrillic", "Latin"},
					},
				},
			},
		},
		{
			description: "Multiple words with mixed scripts",
			line:        "AБ AБ.",
			expected: []*Violation{
				{
					MixedScript: &MixedScriptInfo{
						Text:         "AБ",
						ScriptsFound: []string{"Cyrillic", "Latin"},
					},
				},
				{
					MixedScript: &MixedScriptInfo{
						Text:         "AБ.",
						ScriptsFound: []string{"Cyrillic", "Latin"},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()

			got := mse.FindMixedScripts(tt.line)
			for i := range got {
				sort.Strings(got[i].MixedScript.ScriptsFound)
			}

			if !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("FindMixedScripts() got = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestLoadScriptData(t *testing.T) {
	t.Parallel()

	gotMap, err := loadScriptData(context.Background(), "resources/scripts.txt")
	if err != nil {
		t.Fatalf("loadScriptData returned an error: %v", err)
	}
	if len(gotMap) == 0 {
		t.Errorf("loadScriptData returned an empty map, want non-empty")
	}

	knownEntries := map[rune]string{
		'A': "Latin",
		'Б': "Cyrillic",
		'ᠮ': "Mongolian",
		'𔐀': "Anatolian_Hieroglyphs",
		'ⴰ': "Tifinagh",
	}

	for r, script := range knownEntries {
		if gotMap[r] != script {
			t.Errorf("loadScriptData gotMap[%U] = %v, want %v", r, gotMap[r], script)
		}
	}
}

func TestStringToRune(t *testing.T) {
	t.Parallel()

	tests := []struct {
		description string
		hexStr      string
		expected    rune
		wantErr     bool
	}{
		{
			description: "Valid hex for letter A",
			hexStr:      "41",
			expected:    'A',
			wantErr:     false,
		},
		{
			description: "Valid hex for emoji",
			hexStr:      "1F600",
			expected:    '😀',
			wantErr:     false,
		},
		{
			description: "Invalid hex string",
			hexStr:      "GHIJK",
			expected:    0,
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()

			result, err := stringToRune(tt.hexStr)
			if (err != nil) != tt.wantErr {
				t.Errorf("stringToRune(%q) error = %v, wantErr %v", tt.hexStr, err, tt.wantErr)
				return
			}
			if result != tt.expected {
				t.Errorf("stringToRune(%q) = %v, want %v", tt.hexStr, result, tt.expected)
			}
		})
	}
}

func TestFindMixedScriptsIgnoresInherited(t *testing.T) {
	t.Parallel()

	proc, err := NewMixedScriptsProcessor(context.Background())
	if err != nil {
		t.Fatalf("NewMixedScriptsProcessor returned an error: %v", err)
	}

	tests := []struct {
		description string
		line        string
		expected    []*Violation
	}{
		{
			description: "NFD Latin word with combining acute accent",
			line:        "cafe\u0301",
			expected:    []*Violation{},
		},
		{
			description: "NFD Latin words with combining marks",
			line:        "re\u0301sume\u0301 na\u0308ive",
			expected:    []*Violation{},
		},
		{
			description: "Arabic word with combining vowel marks",
			line:        "\u0643\u064e\u062a\u064e\u0628",
			expected:    []*Violation{},
		},
		{
			description: "Genuine mixed scripts with combining mark still flagged without Inherited",
			line:        "\u0411orld\u0301",
			expected: []*Violation{
				{
					MixedScript: &MixedScriptInfo{
						Text:         "\u0411orld\u0301",
						ScriptsFound: []string{"Cyrillic", "Latin"},
					},
				},
			},
		},
		{
			description: "Latin word with variation selector U+FE0F still flagged",
			line:        "hel\uFE0Flo",
			expected: []*Violation{
				{
					MixedScript: &MixedScriptInfo{
						Text:         "hel\uFE0Flo",
						ScriptsFound: []string{"Inherited", "Latin"},
					},
				},
			},
		},
		{
			description: "Latin word with variation selector U+E0100 still flagged",
			line:        "hel\U000E0100lo",
			expected: []*Violation{
				{
					MixedScript: &MixedScriptInfo{
						Text:         "hel\U000E0100lo",
						ScriptsFound: []string{"Inherited", "Latin"},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()

			got := proc.FindViolations(tt.line)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("FindViolations(%q) got = %#v, want %#v", tt.line, got, tt.expected)
				for _, v := range got {
					t.Errorf("  got violation: text=%q scripts=%v", v.MixedScript.Text, v.MixedScript.ScriptsFound)
				}
			}
		})
	}
}
