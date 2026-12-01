// Package prompts holds every prompt Trelis sends to a model as versioned YAML
// (ADR-0016): the parse-and-validate registry, the renderer, and each prompt's
// content-hash Prompt Version.
package prompts

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/template"
	"text/template/parse"

	"go.yaml.in/yaml/v3"
)

// The two kinds of prompt a model receives: a chat role's system and user
// messages, or a tool's description.
const (
	roleChat = "chat"
	roleTool = "tool"
)

// promptNamePattern is the charset a prompt name may use, so a name:version
// pair in the Prompt Set Version stays unambiguous.
var promptNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// yamlSuffix is the extension of every prompt file; its base name is the
// prompt's name.
const yamlSuffix = ".yaml"

// embeddedPrompts is the prompt set compiled into the binary.
//
//go:embed *.yaml
var embeddedPrompts embed.FS

// prompt is one parsed prompt file: its metadata, its two templates and its
// content hash. A missing side is an empty template.
type prompt struct {
	Name        string   `yaml:"name"`
	Role        string   `yaml:"role"`
	Description string   `yaml:"description"`
	Variables   []string `yaml:"variables"`
	System      string   `yaml:"system"`
	User        string   `yaml:"user"`

	system  *template.Template
	user    *template.Template
	version string
}

// Registry is the validated prompt set: every prompt by name, the sorted
// names, and the Prompt Set Version.
type Registry struct {
	prompts map[string]*prompt
	names   []string
	version string
}

// versionContent is the parsed content a Prompt Version hashes, in a fixed
// field order so YAML formatting and comments never reach the hash.
type versionContent struct {
	Name      string   `json:"name"`
	System    string   `json:"system"`
	User      string   `json:"user"`
	Variables []string `json:"variables"`
}

var (
	defaultOnce     sync.Once
	defaultRegistry *Registry
	defaultErr      error
)

// Load parses and validates the embedded prompt set and installs it as the
// package default. It is safe to call more than once: the set is read once.
// The server calls it at startup and refuses to start on an error.
func Load() (*Registry, error) {
	defaultOnce.Do(func() {
		defaultRegistry, defaultErr = load(embeddedPrompts)
	})
	return defaultRegistry, defaultErr
}

// mustDefault returns the embedded prompt set, loading it if needed. It panics
// when the set is invalid; a test loads the embedded set, so an invalid set is
// a bug, and the panic names a file or variable, never prompt or model content.
func mustDefault() *Registry {
	if _, err := Load(); err != nil {
		panic(err.Error())
	}
	return defaultRegistry
}

// Render renders one prompt's system and user templates with vars. A prompt
// with only one side returns an empty string for the other. A failure names
// the prompt and side only, never a value from vars or the template error.
func (r *Registry) Render(name string, vars map[string]any) (system, user string, err error) {
	p, ok := r.prompts[name]
	if !ok {
		return "", "", fmt.Errorf("prompts: unknown prompt %q", name)
	}
	var systemText, userText strings.Builder
	if err := p.system.Execute(&systemText, vars); err != nil {
		return "", "", fmt.Errorf("prompts: render %q system failed", name)
	}
	if err := p.user.Execute(&userText, vars); err != nil {
		return "", "", fmt.Errorf("prompts: render %q user failed", name)
	}
	return systemText.String(), userText.String(), nil
}

// MustRender renders one prompt from the embedded set at construction or
// startup. It panics when the embedded set is invalid or vars do not fit the
// templates; the panic names only the prompt and side, never a value.
func MustRender(name string, vars map[string]any) (system, user string) {
	system, user, err := mustDefault().Render(name, vars)
	if err != nil {
		panic(err.Error())
	}
	return system, user
}

// Version returns the Prompt Version of name: the first 8 hex characters of
// the sha256 over its parsed name, system, user and variables. An unknown name
// has no version.
func (r *Registry) Version(name string) string {
	p, ok := r.prompts[name]
	if !ok {
		return ""
	}
	return p.version
}

// SetVersion returns the Prompt Set Version: the first 8 hex characters of the
// sha256 over the sorted name:version pairs of every prompt.
func (r *Registry) SetVersion() string {
	return r.version
}

// Names returns every prompt name, sorted.
func (r *Registry) Names() []string {
	return slices.Clone(r.names)
}

// Render renders one prompt from the embedded set.
func Render(name string, vars map[string]any) (system, user string, err error) {
	return mustDefault().Render(name, vars)
}

// Version returns the Prompt Version of name from the embedded set.
func Version(name string) string {
	return mustDefault().Version(name)
}

// SetVersion returns the Prompt Set Version of the embedded set.
func SetVersion() string {
	return mustDefault().SetVersion()
}

// load parses and validates every *.yaml file in fsys.
func load(fsys fs.FS) (*Registry, error) {
	files, err := fs.Glob(fsys, "*"+yamlSuffix)
	if err != nil {
		return nil, fmt.Errorf("prompts: %w", err)
	}
	r := &Registry{prompts: make(map[string]*prompt, len(files))}
	for _, file := range files {
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("prompts: %s: %w", file, err)
		}
		p, err := parsePrompt(file, raw)
		if err != nil {
			return nil, err
		}
		if err := r.add(file, p); err != nil {
			return nil, err
		}
	}
	slices.Sort(r.names)
	r.version = setVersion(r.prompts)
	return r, nil
}

// add puts one parsed prompt into the registry, rejecting a name already used.
func (r *Registry) add(file string, p *prompt) error {
	if _, exists := r.prompts[p.Name]; exists {
		return fmt.Errorf("prompts: %s: prompt %q is already defined", file, p.Name)
	}
	r.prompts[p.Name] = p
	r.names = append(r.names, p.Name)
	return nil
}

// parsePrompt parses and validates one prompt file: the name is a valid prompt
// name matching the file name, the role is known, at least one side is present,
// both templates parse without defined or called templates, and the variables
// they use are exactly the ones declared.
func parsePrompt(file string, raw []byte) (*prompt, error) {
	var p prompt
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&p); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("prompts: %s: the file is empty", file)
		}
		return nil, fmt.Errorf("prompts: %s: %w", file, err)
	}
	if want := strings.TrimSuffix(file, yamlSuffix); p.Name != want {
		return nil, fmt.Errorf("prompts: %s: name is %q, want %q", file, p.Name, want)
	}
	if !promptNamePattern.MatchString(p.Name) {
		return nil, fmt.Errorf("prompts: %s: name %q must match %s", file, p.Name, promptNamePattern)
	}
	if p.Role != roleChat && p.Role != roleTool {
		return nil, fmt.Errorf("prompts: %s: role is %q, want %q or %q", file, p.Role, roleChat, roleTool)
	}
	if p.System == "" && p.User == "" {
		return nil, fmt.Errorf("prompts: %s: neither system nor user is present", file)
	}
	var err error
	if p.system, err = parseTemplate(p.Name+".system", p.System); err != nil {
		return nil, fmt.Errorf("prompts: %s: system: %w", file, err)
	}
	if p.user, err = parseTemplate(p.Name+".user", p.User); err != nil {
		return nil, fmt.Errorf("prompts: %s: user: %w", file, err)
	}
	used := make(map[string]struct{})
	for _, side := range []struct {
		name string
		tmpl *template.Template
	}{
		{"system", p.system},
		{"user", p.user},
	} {
		fields, err := templateVariables(side.tmpl)
		if err != nil {
			return nil, fmt.Errorf("prompts: %s: %s: %w", file, side.name, err)
		}
		for name := range fields {
			used[name] = struct{}{}
		}
	}
	if err := checkVariables(file, used, p.Variables); err != nil {
		return nil, err
	}
	p.version = contentVersion(&p)
	return &p, nil
}

// parseTemplate parses one template side, failing on a missing variable at
// render time instead of printing <no value>.
func parseTemplate(name, text string) (*template.Template, error) {
	return template.New(name).Option("missingkey=error").Parse(text)
}

// checkVariables fails unless the set of variables the templates read from the
// root data equals the declared set.
func checkVariables(file string, used map[string]struct{}, declared []string) error {
	declaredSet := make(map[string]struct{}, len(declared))
	for _, name := range declared {
		if _, duplicate := declaredSet[name]; duplicate {
			return fmt.Errorf("prompts: %s: variable %q is declared twice", file, name)
		}
		declaredSet[name] = struct{}{}
	}
	for _, name := range sortedKeys(used) {
		if _, ok := declaredSet[name]; !ok {
			return fmt.Errorf("prompts: %s: the template uses undeclared variable %q", file, name)
		}
	}
	for _, name := range sortedKeys(declaredSet) {
		if _, ok := used[name]; !ok {
			return fmt.Errorf("prompts: %s: declared variable %q is not used", file, name)
		}
	}
	return nil
}

// templateVariables returns every field of the root data that tmpl reads. It
// rejects a template that defines or calls another one, because the walk does
// not enter an associated template's body.
func templateVariables(tmpl *template.Template) (map[string]struct{}, error) {
	used := make(map[string]struct{})
	if tmpl == nil || tmpl.Tree == nil || tmpl.Root == nil {
		return used, nil
	}
	if len(tmpl.Templates()) > 1 {
		return nil, errors.New("defines or calls another template")
	}
	if err := collectVariables(tmpl.Root, true, used); err != nil {
		return nil, err
	}
	return used, nil
}

// collectVariables walks the parse tree. root says whether the current dot is
// still the data the caller passed, so fields of the values a range or with
// binds are not mistaken for top-level variables.
func collectVariables(node parse.Node, root bool, used map[string]struct{}) error {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := collectVariables(child, root, used); err != nil {
				return err
			}
		}
	case *parse.ActionNode:
		return collectVariables(n.Pipe, root, used)
	case *parse.IfNode:
		if err := collectVariables(n.Pipe, root, used); err != nil {
			return err
		}
		if err := collectVariables(n.List, root, used); err != nil {
			return err
		}
		return collectVariables(n.ElseList, root, used)
	case *parse.RangeNode:
		if err := collectVariables(n.Pipe, root, used); err != nil {
			return err
		}
		if err := collectVariables(n.List, false, used); err != nil {
			return err
		}
		return collectVariables(n.ElseList, root, used)
	case *parse.WithNode:
		if err := collectVariables(n.Pipe, root, used); err != nil {
			return err
		}
		if err := collectVariables(n.List, false, used); err != nil {
			return err
		}
		return collectVariables(n.ElseList, root, used)
	case *parse.PipeNode:
		if n == nil {
			return nil
		}
		for _, command := range n.Cmds {
			if err := collectVariables(command, root, used); err != nil {
				return err
			}
		}
	case *parse.CommandNode:
		for _, argument := range n.Args {
			if err := collectVariables(argument, root, used); err != nil {
				return err
			}
		}
	case *parse.ChainNode:
		return collectVariables(n.Node, root, used)
	case *parse.FieldNode:
		if root && len(n.Ident) > 0 {
			used[n.Ident[0]] = struct{}{}
		}
	case *parse.VariableNode:
		// $.field reads the root data even where a range has rebound the dot.
		if len(n.Ident) > 1 && n.Ident[0] == "$" {
			used[n.Ident[1]] = struct{}{}
		}
	case *parse.TemplateNode:
		return errors.New("calls another template")
	}
	return nil
}

// contentVersion hashes the parsed content of p: its name, system, user and
// variables, with an omitted variable list read as empty and the declared
// variables sorted so their order in the file does not matter.
func contentVersion(p *prompt) string {
	variables := slices.Clone(p.Variables)
	if variables == nil {
		variables = []string{}
	}
	slices.Sort(variables)
	content, err := json.Marshal(versionContent{
		Name:      p.Name,
		System:    p.System,
		User:      p.User,
		Variables: variables,
	})
	if err != nil {
		// Every field is a string or a string slice, which always marshal.
		panic("prompts: encode " + p.Name + ": " + err.Error())
	}
	return shortHash(content)
}

// setVersion hashes the sorted name:version pairs of prompts.
func setVersion(prompts map[string]*prompt) string {
	pairs := make([]string, 0, len(prompts))
	for name, p := range prompts {
		pairs = append(pairs, name+":"+p.version)
	}
	slices.Sort(pairs)
	return shortHash([]byte(strings.Join(pairs, "\n")))
}

// shortHash returns the first 8 hex characters of the sha256 of data.
func shortHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:8]
}

// sortedKeys returns the keys of set in sorted order.
func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
