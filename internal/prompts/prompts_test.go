package prompts

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const validThing = `
name: thing
role: chat
description: A thing
variables: [query]
system: static
user: |-
  {{.query}}
`

// mapFS returns an in-memory prompt set.
func mapFS(files map[string]string) fstest.MapFS {
	fsys := make(fstest.MapFS, len(files))
	for name, data := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return fsys
}

// loadThing loads one thing.yaml prompt.
func loadThing(t *testing.T, source string) *Registry {
	t.Helper()
	registry, err := load(mapFS(map[string]string{"thing.yaml": source}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return registry
}

func TestPromptVersionIgnoresCommentsAndFormatting(t *testing.T) {
	const reformatted = `
# The same prompt, written with different YAML syntax.
name: "thing"
role: chat
description: A thing, described again
variables:
  - query
system: |-
  static
user: |-
  {{.query}}
`
	t.Run("comments and formatting", func(t *testing.T) {
		original := loadThing(t, validThing)
		restated := loadThing(t, reformatted)

		if got, want := restated.Version("thing"), original.Version("thing"); got != want {
			t.Errorf("Prompt Version = %q after a comment or formatting edit, want %q unchanged", got, want)
		}
	})
	t.Run("an omitted variable list is empty", func(t *testing.T) {
		const (
			without = `
name: thing
role: chat
description: A thing
system: static
user: static
`
			withEmpty = `
name: thing
role: chat
description: A thing
variables: []
system: static
user: static
`
		)
		original := loadThing(t, without)
		restated := loadThing(t, withEmpty)

		if got, want := restated.Version("thing"), original.Version("thing"); got != want {
			t.Errorf("Prompt Version = %q with variables: [], want %q for an omitted list", got, want)
		}
	})
}

func TestPromptVersionChangesWithText(t *testing.T) {
	edited := strings.Replace(validThing, "system: static", "system: static.", 1)
	original := loadThing(t, validThing)
	changed := loadThing(t, edited)

	if got, want := changed.Version("thing"), original.Version("thing"); got == want {
		t.Errorf("Prompt Version = %q after a text edit, want it to change from %q", got, want)
	}
}

func TestPromptVersionChangesWithVariables(t *testing.T) {
	const withSummary = `
name: thing
role: chat
description: A thing
variables: [query, summary]
system: |-
  {{if .summary}}static {{.summary}}{{end}}
user: |-
  {{.query}}
`
	original := loadThing(t, validThing)
	changed := loadThing(t, withSummary)

	if got, want := changed.Version("thing"), original.Version("thing"); got == want {
		t.Errorf("Prompt Version = %q after a variables edit, want it to change from %q", got, want)
	}
}

func TestSetVersionHashesSortedNameVersionPairs(t *testing.T) {
	const second = `
name: other
role: tool
description: Another thing
variables: []
system: other
`
	registry, err := load(mapFS(map[string]string{
		"thing.yaml": validThing,
		"other.yaml": second,
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	pairs := []string{"thing:" + registry.Version("thing"), "other:" + registry.Version("other")}
	slices.Sort(pairs)
	if got, want := registry.SetVersion(), shortHash([]byte(strings.Join(pairs, "\n"))); got != want {
		t.Errorf("Prompt Set Version = %q, want the hash over the sorted pairs %q", got, want)
	}
}

func TestSetVersionChangesWhenOnePromptChanges(t *testing.T) {
	const second = `
name: other
role: tool
description: Another thing
variables: []
system: other
`
	original, err := load(mapFS(map[string]string{"thing.yaml": validThing, "other.yaml": second}))
	if err != nil {
		t.Fatalf("load original: %v", err)
	}
	edited, err := load(mapFS(map[string]string{
		"thing.yaml": strings.Replace(validThing, "system: static", "system: static.", 1),
		"other.yaml": second,
	}))
	if err != nil {
		t.Fatalf("load edited: %v", err)
	}

	if got, want := edited.SetVersion(), original.SetVersion(); got == want {
		t.Errorf("Prompt Set Version = %q after one prompt changed, want it to change from %q", got, want)
	}
}

func TestPromptUsedInAnIfIsAVariable(t *testing.T) {
	const withSummary = `
name: thing
role: chat
description: A thing
variables: [summary]
system: |-
  {{if .summary}}static {{.summary}}{{end}}
user: static
`
	if _, err := load(mapFS(map[string]string{"thing.yaml": withSummary})); err != nil {
		t.Fatalf("load: %v", err)
	}
}

func TestRootVariableInsideARangeIsAVariable(t *testing.T) {
	const ranged = `
name: thing
role: chat
description: A thing
variables: [sources, query]
system: static
user: |-
  {{range .sources}}{{$.query}}{{end}}
`
	if _, err := load(mapFS(map[string]string{"thing.yaml": ranged})); err != nil {
		t.Fatalf("load: %v", err)
	}
}

func TestRenderNamesOnlyThePromptAndSide(t *testing.T) {
	const ranging = `
name: thing
role: chat
description: A thing
variables: [query]
system: static
user: |-
  {{range .query}}{{end}}
`
	registry := loadThing(t, ranging)

	_, _, err := registry.Render("thing", map[string]any{"query": "SECRET-QUERY"})
	if err == nil {
		t.Fatal("Render accepted a value it cannot range over, want an error")
	}
	if got, want := err.Error(), `prompts: render "thing" user failed`; got != want {
		t.Errorf("render error = %q, want %q", got, want)
	}
	if strings.Contains(err.Error(), "SECRET-QUERY") {
		t.Errorf("render error = %q, want no value from the data", err)
	}
}

func TestRenderFailsOnAMissingVariable(t *testing.T) {
	registry := loadThing(t, validThing)

	_, _, err := registry.Render("thing", map[string]any{})
	if err == nil {
		t.Fatal("Render accepted vars without the declared query, want an error")
	}
	if got, want := err.Error(), `prompts: render "thing" user failed`; got != want {
		t.Errorf("render error = %q, want %q", got, want)
	}
}

func TestLoadRejectsAnInvalidPromptName(t *testing.T) {
	const source = `
name: Thing-Name
role: chat
description: A thing
variables: []
system: static
`
	_, err := load(mapFS(map[string]string{"Thing-Name.yaml": source}))
	if err == nil {
		t.Fatal("load accepted a name outside the prompt charset, want an error")
	}
	if !strings.Contains(err.Error(), "^[a-z][a-z0-9_]*$") {
		t.Errorf("load error = %q, want it to name the prompt name pattern", err)
	}
}

func TestLoadRejectsInvalidPrompts(t *testing.T) {
	const rangeBody = `
name: thing
role: chat
description: A thing
variables: [history, question]
user: |-
  {{range .history}}{{.Question}}{{end}}
`
	for name, tc := range map[string]struct {
		source string
		want   string
	}{
		"undeclared variable": {
			source: strings.Replace(validThing, "variables: [query]", "variables: []", 1),
			want:   `undeclared variable "query"`,
		},
		"unused declared variable": {
			source: strings.Replace(validThing, "variables: [query]", "variables: [query, summary]", 1),
			want:   `declared variable "summary" is not used`,
		},
		"variable only inside range": {
			source: rangeBody,
			want:   `declared variable "question" is not used`,
		},
		"duplicate declared variable": {
			source: strings.Replace(validThing, "variables: [query]", "variables: [query, query]", 1),
			want:   `variable "query" is declared twice`,
		},
		"bad template": {
			source: strings.Replace(validThing, "{{.query}}", "{{.query", 1),
			want:   "user:",
		},
		"another template": {
			source: `
name: thing
role: chat
description: A thing
variables: []
system: |-
  {{define "other"}}x{{end}}{{template "other"}}
`,
			want: "another template",
		},
		"template call": {
			source: `
name: thing
role: chat
description: A thing
variables: []
system: |-
  {{template "other"}}
`,
			want: "another template",
		},
		"name and file differ": {
			source: strings.Replace(validThing, "name: thing", "name: other", 1),
			want:   `name is "other", want "thing"`,
		},
		"unknown role": {
			source: strings.Replace(validThing, "role: chat", "role: system", 1),
			want:   `role is "system"`,
		},
		"no template": {
			source: `
name: thing
role: chat
description: A thing
variables: []
system: ""
user: ""
`,
			want: "neither system nor user",
		},
		"empty file": {
			source: "",
			want:   "the file is empty",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(mapFS(map[string]string{"thing.yaml": tc.source}))
			if err == nil {
				t.Fatalf("load accepted the prompt, want an error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("load error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestRegistryRejectsADuplicateName(t *testing.T) {
	registry := &Registry{prompts: make(map[string]*prompt)}
	p := &prompt{Name: "thing"}
	if err := registry.add("thing.yaml", p); err != nil {
		t.Fatalf("add first: %v", err)
	}
	if err := registry.add("thing.yaml", p); err == nil {
		t.Error("add accepted a duplicate name, want an error")
	}
}

func TestNamesAreSorted(t *testing.T) {
	const second = `
name: other
role: tool
description: Another thing
variables: []
system: other
`
	registry, err := load(mapFS(map[string]string{
		"thing.yaml": validThing,
		"other.yaml": second,
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got, want := registry.Names(), []string{"other", "thing"}; !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
}
