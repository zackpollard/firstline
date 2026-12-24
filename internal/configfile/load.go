package configfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

type position struct {
	file string
	line int
}

type item[T any] struct {
	pos    position
	fields map[string]position
	skip   bool // because this version doesn't have its kind
	v      T
}

func (x item[T]) field(key string) position {
	if p, ok := x.fields[key]; ok {
		return p
	}
	return x.pos
}

type files struct {
	stores      []item[requests.SecretStore]
	secrets     []item[requests.RequestSecret]
	requests    []item[requests.Request]
	groups      []item[group]
	components  []item[component]
	sources     []item[source]
	checks      []item[checkRule]
	monitors    []item[monitor]
	pingKey     *item[string]
	users       []item[user]
	rotas       []item[rota]
	escalations []item[escalation]
	policies    []item[policyRule]
	books       []item[runbook]
	plugins     []item[pinnedPlugin]
	app         *item[appConfig]
	repos       []item[settings.RepositoryInput]
	settings    map[string]any
	// defined is whether the files say anything at all, if only that a list is empty.
	defined bool
	errors  []error
	// strict makes an integration that this version doesn't have a mistake. Without it, the
	// item that names one is left alone, and skipped says so.
	strict  bool
	skipped []error
}

func (f *files) lacks(pos position, what string, err error) {
	if f.strict {
		f.bad(pos, "%s: %v", what, err)
		return
	}
	f.skipped = append(f.skipped, fmt.Errorf("%s:%d: %s: %w", pos.file, pos.line, what, err))
}

// available asks the registries each time, because plugins come and go.
var available = domain.Kinds{Engines: engines.Providers.Kinds, Targets: targets.Providers.Kinds}

func unknown(err error) bool {
	_, ok := errors.AsType[*domain.UnknownKindError](err)
	return ok
}

func (f *files) bad(pos position, msg string, args ...any) {
	f.errors = append(f.errors, fmt.Errorf("%s:%d: %s", pos.file, pos.line, fmt.Sprintf(msg, args...)))
}

func readDir(dir string) (map[string]string, error) {
	out := map[string]string{}
	for _, sub := range []string{"", "runbooks"} {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if sub != "" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the configuration files: %w", err)
		}
		for _, e := range entries {
			ext := filepath.Ext(e.Name())
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") || sub == "" && ext != ".yaml" && ext != ".yml" || sub != "" && ext != ".md" {
				continue
			}
			name := filepath.Join(sub, e.Name())
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return nil, fmt.Errorf("read the configuration files: %w", err)
			}
			out[name] = strings.ReplaceAll(string(b), "\r\n", "\n")
		}
	}
	return out, nil
}

func parse(data map[string]string, strict bool) *files {
	f := &files{settings: map[string]any{}, strict: strict}
	var names []string
	for name := range data {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		f.load(name, data[name])
	}
	return f
}

func (f *files) load(name, text string) {
	md := filepath.Ext(name) == ".md"
	var body string
	if md {
		rest, ok := strings.CutPrefix(text, "---\n")
		head, tail, closed := strings.Cut(rest, "\n---\n")
		if !ok || !closed {
			f.bad(position{name, 1}, "Expected YAML front matter between two --- lines")
			return
		}
		text, body = "\n"+head, tail
	}
	doc, err := parser.ParseBytes([]byte(text), 0)
	if err != nil {
		pos := position{name, 1}
		if e, ok := errors.AsType[yaml.Error](err); ok && e.GetToken() != nil {
			pos.line = e.GetToken().Position.Line
			f.bad(pos, "%s", e.GetMessage())
		} else {
			f.bad(pos, "Invalid YAML")
		}
		return
	}
	if md && len(doc.Docs) != 1 {
		f.bad(position{name, 1}, "Expected one runbook header")
		return
	}
	for _, d := range doc.Docs {
		if d.Body == nil {
			continue
		}
		root, ok := d.Body.(*ast.MappingNode)
		if !ok {
			f.bad(at(name, d.Body), "Expected a mapping")
			continue
		}
		f.defined = f.defined || md
		if md {
			book := decode[runbook](f, name, root)
			book.v.Body = body
			f.books = append(f.books, book)
			continue
		}
		for _, kv := range root.Values {
			key := kv.Key.GetToken().Value
			if key == "githubApp" {
				if f.app != nil {
					f.bad(at(name, kv.Key), "Only one GitHub App can be connected")
				}
				x := decode[appConfig](f, name, kv.Value)
				f.app = &x
				f.defined = true
				continue
			}
			if key == "pingKey" {
				if f.pingKey != nil {
					f.bad(at(name, kv.Key), "There can only be one ping key")
				}
				x := decode[string](f, name, kv.Value)
				f.pingKey = &x
				f.defined = true
				continue
			}
			if key == "settings" {
				f.sections(name, kv.Value)
				f.defined = f.defined || len(f.settings) > 0
				continue
			}
			seq, ok := kv.Value.(*ast.SequenceNode)
			if !ok {
				f.bad(at(name, kv.Key), "Unknown key or missing list for %s", key)
				continue
			}
			f.defined = true
			switch key {
			case "groups":
				loadList(f, name, seq, &f.groups)
			case "components":
				loadList(f, name, seq, &f.components)
			case "sources":
				loadList(f, name, seq, &f.sources)
			case "checkRules":
				loadList(f, name, seq, &f.checks)
			case "monitors":
				loadList(f, name, seq, &f.monitors)
			case "users":
				loadList(f, name, seq, &f.users)
			case "rotas":
				loadList(f, name, seq, &f.rotas)
			case "escalationPolicies":
				loadList(f, name, seq, &f.escalations)
			case "secretStores":
				loadList(f, name, seq, &f.stores)
			case "secrets":
				loadList(f, name, seq, &f.secrets)
			case "requests":
				loadList(f, name, seq, &f.requests)
			case "repositories":
				loadList(f, name, seq, &f.repos)
			case "policyRules":
				loadList(f, name, seq, &f.policies)
			case "plugins":
				loadList(f, name, seq, &f.plugins)
			default:
				f.bad(at(name, kv.Key), "Unknown key %s", key)
			}
		}
	}
}

func at(name string, n ast.Node) position { return position{name, n.GetToken().Position.Line} }
func loadList[T any](f *files, name string, seq *ast.SequenceNode, target *[]item[T]) {
	for _, node := range seq.Values {
		*target = append(*target, decode[T](f, name, node))
	}
}

func decode[T any](f *files, name string, n ast.Node) item[T] {
	if anchor, ok := n.(*ast.AnchorNode); ok {
		n = anchor.Value
	}
	x := item[T]{pos: at(name, n), fields: map[string]position{}}
	if m, ok := n.(*ast.MappingNode); ok {
		for _, kv := range m.Values {
			x.fields[kv.Key.GetToken().Value] = at(name, kv.Key)
		}
	}
	f.keys(name, n, reflect.TypeFor[T]())
	data, err := asJSON(n)
	if err == nil {
		err = json.Unmarshal(data, &x.v)
	}
	if wrong, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && wrong.Field != "" {
		key, _, _ := strings.Cut(wrong.Field, ".")
		f.bad(x.field(key), "%s can't be a %s", wrong.Field, wrong.Value)
	} else if err != nil {
		f.bad(x.pos, "Invalid field type or value")
	}
	return x
}

func asJSON(n ast.Node) ([]byte, error) {
	var value any
	if err := yaml.NodeToValue(n, &value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// Check the syntax tree before decoding so every misspelled key gets its own line.
func (f *files) keys(name string, n ast.Node, t reflect.Type) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch node := n.(type) {
	case *ast.AnchorNode:
		f.keys(name, node.Value, t)
	case *ast.MappingNode:
		if t.Kind() != reflect.Struct {
			return
		}
		fields := map[string]reflect.Type{}
		for field := range t.Fields() {
			key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if key != "" && key != "-" {
				fields[key] = field.Type
			}
		}
		for _, kv := range node.Values {
			key := kv.Key.GetToken().Value
			if typ, ok := fields[key]; ok {
				f.keys(name, kv.Value, typ)
			} else {
				f.bad(at(name, kv.Key), "Unknown key %s", key)
			}
		}
	case *ast.SequenceNode:
		if t.Kind() == reflect.Slice {
			for _, v := range node.Values {
				f.keys(name, v, t.Elem())
			}
		}
	case *ast.NullNode:
		f.bad(at(name, n), "A value is required")
	}
}

func (f *files) sections(name string, node ast.Node) {
	m, ok := node.(*ast.MappingNode)
	if !ok {
		f.bad(at(name, node), "Expected settings sections")
		return
	}
	f.keys(name, node, reflect.TypeFor[domain.Settings]())
	for _, kv := range m.Values {
		key := kv.Key.GetToken().Value
		pos := at(name, kv.Key)
		if _, exists := f.settings[key]; exists {
			f.bad(pos, "Duplicate settings section %s", key)
			continue
		}
		data, err := asJSON(kv.Value)
		if err != nil || bytes.Equal(data, []byte("null")) {
			f.bad(pos, "Invalid settings")
			continue
		}
		value, kinds, err := domain.SettingsSection(key, data, available)
		if err != nil {
			f.bad(pos, "%s: %v", key, err)
			continue
		}
		for _, kind := range kinds {
			f.lacks(pos, key, kind)
		}
		f.settings[key] = value
	}
}
