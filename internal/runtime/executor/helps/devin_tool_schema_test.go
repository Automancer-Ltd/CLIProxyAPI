package helps

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestIsDevinGeminiModel(t *testing.T) {
	for model, want := range map[string]bool{
		"devin/gemini-4-neon":         true,
		"devin/gemini-helium":         true,
		"devin/gemini-4-neon(medium)": true,
		"devin/gemini-4-neon:medium":  true,
		"gemini-3-8-flash":            true,
		"devin/swe-2-1":               false,
		"devin/swe-2":                 false,
		"devin/claude-opus-5-5":       false,
		"":                            false,
	} {
		if got := IsDevinGeminiModel(model); got != want {
			t.Errorf("IsDevinGeminiModel(%q) = %v, want %v", model, got, want)
		}
	}
}

func TestNormalizeDevinGeminiToolParameters(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  string
		equal bool
	}{
		{
			name: "omp grep nullable number",
			in:   `{"type":"object","properties":{"skip":{"type":["number","null"],"description":"skip first N"}}}`,
			want: `{"type":"object","properties":{"skip":{"type":"number","nullable":true,"description":"skip first N"}}}`,
		},
		{
			name: "multi type becomes anyOf branches with siblings",
			in:   `{"type":"object","properties":{"v":{"type":["string","number"],"description":"d"}}}`,
			want: `{"type":"object","properties":{"v":{"description":"d","anyOf":[{"type":"string","description":"d"},{"type":"number","description":"d"}]}}}`,
		},
		{
			name: "multi type with null keeps a null branch",
			in:   `{"type":"object","properties":{"v":{"type":["string","number","null"],"minimum":1}}}`,
			want: `{"type":"object","properties":{"v":{"minimum":1,"anyOf":[{"type":"string","minimum":1},{"type":"number","minimum":1},{"type":"null","minimum":1}]}}}`,
		},
		{
			name: "single type array without null",
			in:   `{"type":"object","properties":{"n":{"type":["number"]}}}`,
			want: `{"type":"object","properties":{"n":{"type":"number"}}}`,
		},
		{
			name: "property named type and array items",
			in:   `{"type":"object","properties":{"type":{"type":["string","null"],"enum":["a",null]},"arr":{"type":"array","items":{"type":["integer","null"]}}}}`,
			want: `{"type":"object","properties":{"type":{"type":"string","nullable":true,"enum":["a",null]},"arr":{"type":"array","items":{"type":"integer","nullable":true}}}}`,
		},
		{
			name: "nested object property",
			in:   `{"type":"object","properties":{"o":{"type":"object","properties":{"deep":{"type":["boolean","null"]}}}}}`,
			want: `{"type":"object","properties":{"o":{"type":"object","properties":{"deep":{"type":"boolean","nullable":true}}}}}`,
		},
		{
			name: "tuple prefix items",
			in:   `{"type":"object","properties":{"t":{"type":"array","prefixItems":[{"type":["string","null"]}]}}}`,
			want: `{"type":"object","properties":{"t":{"type":"array","prefixItems":[{"type":"string","nullable":true}]}}}`,
		},
		{
			name: "existing anyOf is merged, not replaced",
			in:   `{"type":"object","properties":{"v":{"type":["string","number"],"anyOf":[{"type":"boolean"}]}}}`,
			want: `{"type":"object","properties":{"v":{"anyOf":[{"type":"string"},{"type":"number"},{"type":"boolean"}]}}}`,
		},
		{
			name:  "non-schema data is not rewritten",
			in:    `{"type":"object","properties":{"v":{"type":"string","enum":["number,null"],"const":{"type":["number","null"]},"default":{"type":["x"]}}}}`,
			want:  `{"type":"object","properties":{"v":{"type":"string","enum":["number,null"],"const":{"type":["number","null"]},"default":{"type":["x"]}}}}`,
			equal: true,
		},
		{
			name: "root array type",
			in:   `{"type":["object","null"],"properties":{"a":{"type":"string"}}}`,
			want: `{"type":"object","nullable":true,"properties":{"a":{"type":"string"}}}`,
		},
		{
			name:  "already fine is unchanged",
			in:    `{"type":"object","properties":{"n":{"type":"number","nullable":true},"s":{"anyOf":[{"type":"number"},{"type":"null"}]}}}`,
			want:  `{"type":"object","properties":{"n":{"type":"number","nullable":true},"s":{"anyOf":[{"type":"number"},{"type":"null"}]}}}`,
			equal: true,
		},
		{
			name:  "empty and non-object pass through",
			in:    ``,
			want:  ``,
			equal: true,
		},
		{
			name:  "null-only type array is left alone",
			in:    `{"type":"object","properties":{"n":{"type":["null"]}}}`,
			want:  `{"type":"object","properties":{"n":{"type":["null"]}}}`,
			equal: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(NormalizeDevinGeminiToolParameters([]byte(tc.in)))
			if got != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
			if tc.equal && got != tc.in {
				t.Fatalf("changed despite equal=true: got %s in %s", got, tc.in)
			}
			// Every result must still be valid JSON.
			if tc.want != "" && !ojson.ParseBytes([]byte(got)).IsObject() {
				t.Fatalf("result is not a JSON object: %s", got)
			}
		})
	}
}
