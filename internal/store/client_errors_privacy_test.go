package store

import (
	"fmt"
	"os"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestClientErrorRoutesMatchFrontendRouter(t *testing.T) {
	data, err := os.ReadFile("../../frontend/src/router.tsx")
	if err != nil {
		t.Fatal(err)
	}
	if err := clientErrorRouteParity(string(data)); err != nil {
		t.Fatal(err)
	}
}

// This test-only parser is exercised with mutations without changing the router.
func clientErrorRouteParity(data string) error {
	_, source, ok := strings.Cut(data, "const routes = ")
	if !ok {
		return fmt.Errorf("frontend route declaration missing")
	}
	source, _, _ = strings.Cut(source, "export default")
	// Tokenize route object scopes, skipping comments and string literals. Each
	// route inherits its enclosing path, including pathless layout objects.
	quoted := `"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|` + "`(?:\\\\.|[^`\\\\])*`"
	tokens := regexp.MustCompile(`(?s)//[^\n]*|/\*.*?\*/|\bpath\s*:\s*(?:` + quoted + `)|\bpath\s*:|\bindex\s*:\s*true|` + quoted + `|[{}]`)
	type route struct {
		parent *route
		path   string
		index  bool
	}
	var stack, nodes []*route
	for _, token := range tokens.FindAllString(source, -1) {
		switch {
		case token == "{":
			node := &route{}
			if len(stack) > 0 {
				node.parent = stack[len(stack)-1]
			}
			stack, nodes = append(stack, node), append(nodes, node)
		case token == "}":
			if len(stack) == 0 {
				return fmt.Errorf("unbalanced frontend route object")
			}
			stack = stack[:len(stack)-1]
		case strings.HasPrefix(token, "path"):
			_, value, _ := strings.Cut(token, ":")
			value, err := clientErrorRouteLiteral(strings.TrimSpace(value))
			if err != nil || len(stack) == 0 {
				return fmt.Errorf("unreadable frontend path %q: %v", token, err)
			}
			stack[len(stack)-1].path = value
		case strings.HasPrefix(token, "index"):
			if len(stack) == 0 {
				return fmt.Errorf("frontend index outside route object")
			}
			stack[len(stack)-1].index = true
		}
	}
	if len(stack) != 0 {
		return fmt.Errorf("unclosed frontend route object")
	}
	wantSet := map[string]bool{}
	for _, node := range nodes {
		if node.path == "" && !node.index {
			continue
		}
		parts := []string{node.path}
		for parent := node.parent; parent != nil; parent = parent.parent {
			parts = append([]string{parent.path}, parts...)
		}
		wantSet[path.Join("/", path.Join(parts...))] = true
	}
	var want []string
	for value := range wantSet {
		want = append(want, value)
	}
	got := append([]string(nil), clientErrorRoutes...)
	sort.Strings(got)
	sort.Strings(want)
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		return fmt.Errorf("diagnostic routes differ from frontend router:\nGo: %q\nTS: %q", got, want)
	}
	return nil
}

// Decode multi-character JavaScript strings; Go's Unquote treats single quotes
// as rune literals. Computed paths fail closed instead of silently disappearing.
func clientErrorRouteLiteral(value string) (string, error) {
	if len(value) < 2 || !strings.ContainsRune("\"'`", rune(value[0])) || value[len(value)-1] != value[0] {
		return "", fmt.Errorf("path requires a quoted literal")
	}
	quote := value[0]
	value = value[1 : len(value)-1]
	if quote == '`' {
		if strings.Contains(value, "${") || strings.Contains(value, `\`) {
			return "", fmt.Errorf("path requires a static template literal without escapes")
		}
		return value, nil
	}
	var decoded strings.Builder
	for value != "" {
		r, _, rest, err := strconv.UnquoteChar(value, quote)
		if err != nil {
			return "", err
		}
		decoded.WriteRune(r)
		value = rest
	}
	return decoded.String(), nil
}

func TestClientErrorAcceptsOnlyExactRouteTemplates(t *testing.T) {
	for _, route := range clientErrorRoutes {
		t.Run(route, func(t *testing.T) {
			safe := (ClientError{Kind: "js_error", Build: "r1", Route: route}).Sanitized()
			if safe.Route != route {
				t.Fatalf("template %q changed to %q", route, safe.Route)
			}
		})
	}
	for _, route := range []string{"", "/users/alice/profile", "/users/alice/data", "/stations/private-id", "/stations/:id", "/admin/reports/private-report-id", "/invite#token=AbCdEfGh12", "/?code=private", "/you?code=private", "https://example.test/you", `C:\Users\alice\x.txt`, "//192.0.2.1/private"} {
		t.Run("other_"+route, func(t *testing.T) {
			if safe := (ClientError{Kind: "js_error", Build: "r1", Route: route}).Sanitized(); safe.Route != "other" {
				t.Fatalf("concrete/unknown route %q retained as %q", route, safe.Route)
			}
		})
	}
}

// Each quote style must be parsed both for existing routes and for additions.
// The mutations repeat every router-parity probe in Astra's re-review.
func TestClientErrorRouteParityDetectsQuotedMutations(t *testing.T) {
	source, err := os.ReadFile("../../frontend/src/router.tsx")
	if err != nil {
		t.Fatal(err)
	}
	for _, quote := range []string{"\"", "'", "`"} {
		t.Run(quote, func(t *testing.T) {
			fixture := string(source)
			for _, route := range []string{"stories", "admin", "production"} {
				fixture = strings.ReplaceAll(fixture, "path: \""+route+"\"", "path: "+quote+route+quote)
			}
			t.Run("equivalent", func(t *testing.T) {
				if err := clientErrorRouteParity(fixture); err != nil {
					t.Fatal("equivalent quoted fixture diverged", err)
				}
			})
			for _, mutation := range []struct{ name, source string }{
				{"addition", strings.Replace(string(source), "children: [", "children: [{ path: "+quote+"rereview-probe"+quote+" },", 1)},
				{"rename", strings.Replace(string(source), `path: "stories"`, "path: "+quote+"rereview-stories"+quote, 1)},
				{"nested_parent", strings.Replace(string(source), `path: "admin"`, "path: "+quote+"rereview-admin"+quote, 1)},
				{"deletion", strings.Replace(fixture, "path: "+quote+"stories"+quote, "", 1)},
			} {
				t.Run(mutation.name, func(t *testing.T) {
					if err := clientErrorRouteParity(mutation.source); err == nil {
						t.Fatal("router divergence silently passed")
					}
				})
			}
		})
	}
}
