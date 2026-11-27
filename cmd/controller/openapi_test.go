package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// openAPIPath is the controller's API contract, relative to this package.
var openAPIPath = filepath.Join("..", "..", "api", "openapi.json")

type openAPIOperation struct {
	Responses map[string]json.RawMessage `json:"responses"`
}

type openAPISchema struct {
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
	Enum       []string                   `json:"enum"`
}

type openAPIDocument struct {
	OpenAPI    string                                `json:"openapi"`
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]openAPISchema `json:"schemas"`
	} `json:"components"`
}

// openAPIMethods are the operation keys of an OpenAPI path item.
var openAPIMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func loadOpenAPI(t *testing.T) (openAPIDocument, []byte) {
	t.Helper()

	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatalf("read %s: %v", openAPIPath, err)
	}

	var doc openAPIDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", openAPIPath, err)
	}
	if doc.OpenAPI != "3.1.0" {
		t.Fatalf("openapi = %q, want 3.1.0", doc.OpenAPI)
	}

	return doc, raw
}

// documentedRoutes returns the "METHOD /path" set of the document, in
// http.ServeMux pattern form.
func documentedRoutes(doc openAPIDocument) []string {
	var routes []string
	for path, item := range doc.Paths {
		for key := range item {
			if slices.Contains(openAPIMethods, key) {
				routes = append(routes, strings.ToUpper(key)+" "+path)
			}
		}
	}
	sort.Strings(routes)
	return routes
}

// registeredRoutes returns every pattern passed to HandleFunc or Handle in
// the non-test sources of this package. A pattern that is not a string
// literal fails the test, so no route can escape the comparison.
func registeredRoutes(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob sources: %v", err)
	}

	fset := token.NewFileSet()
	var routes []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") || len(call.Args) == 0 {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s: %s pattern is not a string literal; the OpenAPI route test cannot see it",
					fset.Position(call.Pos()), sel.Sel.Name)
				return true
			}
			pattern, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s: unquote pattern: %v", fset.Position(lit.Pos()), err)
				return true
			}
			routes = append(routes, pattern)
			return true
		})
	}
	sort.Strings(routes)
	return routes
}

// TestOpenAPIRoutesMatchRouter keeps api/openapi.json and the controller
// mux in sync in both directions.
func TestOpenAPIRoutesMatchRouter(t *testing.T) {
	doc, _ := loadOpenAPI(t)

	documented := documentedRoutes(doc)
	registered := registeredRoutes(t)

	if !slices.Equal(documented, registered) {
		for _, r := range registered {
			if !slices.Contains(documented, r) {
				t.Errorf("route %q is registered but not in %s", r, openAPIPath)
			}
		}
		for _, r := range documented {
			if !slices.Contains(registered, r) {
				t.Errorf("route %q is in %s but not registered", r, openAPIPath)
			}
		}
	}

	// Each documented route must resolve to exactly that pattern on the
	// real router, which confirms the source scan above.
	mux, ok := newRouter(nil).(*http.ServeMux)
	if !ok {
		t.Fatalf("newRouter does not return *http.ServeMux")
	}
	for _, route := range documented {
		method, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequest(method, "http://127.0.0.1:9000"+strings.ReplaceAll(path, "{id}", "demo"), nil)
		if _, pattern := mux.Handler(req); pattern != route {
			t.Errorf("%s %s resolves to pattern %q, want %q", method, path, pattern, route)
		}
	}
}

// TestOpenAPIRefsResolve checks that every local $ref names an existing
// node of the document.
func TestOpenAPIRefsResolve(t *testing.T) {
	_, raw := loadOpenAPI(t)

	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("parse: %v", err)
	}

	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, child := range v {
				if k == "$ref" {
					ref, _ := child.(string)
					if !resolvePointer(root, ref) {
						t.Errorf("unresolved $ref %q", ref)
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(root)
}

func resolvePointer(root any, ref string) bool {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	node := root
	for _, part := range strings.Split(rest, "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = m[part]; !ok {
			return false
		}
	}
	return true
}

// jsonFields returns the JSON field names of a struct type and whether
// each is tagged omitempty.
func jsonFields(t *testing.T, typ reflect.Type) map[string]bool {
	t.Helper()

	fields := make(map[string]bool)
	for i := range typ.NumField() {
		f := typ.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" || !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		fields[name] = slices.Contains(strings.Split(opts, ","), "omitempty")
	}
	return fields
}

func schemaNamed(t *testing.T, doc openAPIDocument, name string) openAPISchema {
	t.Helper()

	s, ok := doc.Components.Schemas[name]
	if !ok {
		t.Fatalf("schema %s missing from %s", name, openAPIPath)
	}
	for _, r := range s.Required {
		if _, ok := s.Properties[r]; !ok {
			t.Errorf("schema %s: required %q is not a property", name, r)
		}
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestOpenAPISchemasMatchStructs compares named schemas with the Go types
// that are encoded or decoded for them: the property set must equal the
// JSON field set, and every field without omitempty must be required.
func TestOpenAPISchemasMatchStructs(t *testing.T) {
	doc, _ := loadOpenAPI(t)

	cases := []struct {
		schema string
		typ    reflect.Type
	}{
		{"AppSummary", reflect.TypeFor[atlasdocker.App]()},
		{"AppDetail", reflect.TypeFor[atlasdocker.AppDetail]()},
		{"ProxyStatus", reflect.TypeFor[proxySyncStatus]()},
		{"SkippedRoute", reflect.TypeFor[proxySkippedRoute]()},
		{"StreamEvent", reflect.TypeFor[atlasdocker.DeployEvent]()},
		{"DeploySpec", reflect.TypeFor[atlasdocker.DeploySpec]()},
		{"VolumeSpec", reflect.TypeFor[atlasdocker.VolumeSpec]()},
		{"ReadinessSpec", reflect.TypeFor[atlasdocker.ReadinessSpec]()},
	}

	for _, tc := range cases {
		t.Run(tc.schema, func(t *testing.T) {
			s := schemaNamed(t, doc, tc.schema)
			fields := jsonFields(t, tc.typ)

			if got, want := sortedKeys(s.Properties), sortedKeys(fields); !slices.Equal(got, want) {
				t.Errorf("schema %s properties = %v, want %s JSON fields %v", tc.schema, got, tc.typ, want)
			}
			for name, omitempty := range fields {
				if !omitempty && !slices.Contains(s.Required, name) {
					t.Errorf("schema %s: %q is always encoded but not required", tc.schema, name)
				}
			}
		})
	}
}

// TestOpenAPIResponsesMatchHandlers decodes real handler responses (built
// from map literals, so there is no struct to reflect on) and compares
// their keys and status codes with the documented schemas.
func TestOpenAPIResponsesMatchHandlers(t *testing.T) {
	doc, _ := loadOpenAPI(t)

	const deployBody = `{"name":"demo","image":"nginx:stable-alpine","host_port":8081,"container_port":80,"memory_mb":128,"cpus":0.5}`

	mock := func() AppManager {
		return &mockAppManager{deployedID: "cid", logs: "line\n"}
	}

	cases := []struct {
		name    string
		manager func() AppManager
		method  string
		path    string // documented path
		url     string
		body    string
		schema  string
	}{
		{"health", func() AppManager { return nil }, "get", "/health", "/health", "", "Health"},
		{"proxy status", func() AppManager { return nil }, "get", "/proxy/status", "/proxy/status", "", "ProxyStatus"},
		{"manager unavailable", func() AppManager { return nil }, "get", "/apps", "/apps", "", "Error"},
		{"logs", mock, "get", "/apps/{id}/logs", "/apps/demo/logs", "", "AppLogs"},
		{"deploy", mock, "post", "/deploy", "/deploy", deployBody, "DeployResponse"},
		{"deploy invalid", mock, "post", "/deploy", "/deploy", "{", "Error"},
		{"stop", mock, "post", "/apps/{id}/stop", "/apps/demo/stop", "", "LifecycleResponse"},
		{"delete", mock, "delete", "/apps/{id}", "/apps/demo", "", "LifecycleResponse"},
		{"start", mock, "post", "/apps/{id}/start", "/apps/demo/start", "", "LifecycleReadinessResponse"},
		{"restart", mock, "post", "/apps/{id}/restart", "/apps/demo/restart", "", "LifecycleReadinessResponse"},
		{"rollback", func() AppManager { return newRedeployControllerFake() }, "post", "/apps/{id}/rollback", "/apps/demo/rollback", "", "RollbackResponse"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newRouter(tc.manager()).ServeHTTP(rec, newLocalRequest(strings.ToUpper(tc.method), tc.url, tc.body))

			var op openAPIOperation
			if err := json.Unmarshal(doc.Paths[tc.path][tc.method], &op); err != nil {
				t.Fatalf("operation %s %s: %v", tc.method, tc.path, err)
			}
			if _, ok := op.Responses[strconv.Itoa(rec.Code)]; !ok {
				t.Errorf("status %d is not documented for %s %s", rec.Code, tc.method, tc.path)
			}

			var body map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}

			s := schemaNamed(t, doc, tc.schema)
			if got, want := sortedKeys(body), sortedKeys(s.Properties); !slices.Equal(got, want) {
				t.Errorf("response keys = %v, schema %s properties = %v", got, tc.schema, want)
			}
		})
	}
}

// enumOf returns the enum of a named schema, or of one of its properties
// when property is not empty.
func enumOf(t *testing.T, doc openAPIDocument, schema, property string) []string {
	t.Helper()

	s := schemaNamed(t, doc, schema)
	if property == "" {
		return s.Enum
	}
	var p openAPISchema
	if err := json.Unmarshal(s.Properties[property], &p); err != nil {
		t.Fatalf("schema %s.%s: %v", schema, property, err)
	}
	return p.Enum
}

// TestOpenAPIEnumsMatchConstants keeps the documented vocabularies equal
// to the constants the controller and manager emit.
func TestOpenAPIEnumsMatchConstants(t *testing.T) {
	doc, _ := loadOpenAPI(t)

	cases := []struct {
		name     string
		schema   string
		property string
		want     []string
	}{
		{"proxy_sync", "ProxySyncOutcome", "", []string{
			string(proxySyncSynced), string(proxySyncUnchanged), string(proxySyncFailed),
			string(proxySyncDeferred), string(proxySyncUnavailable),
		}},
		{"readiness", "ReadinessStatus", "", []string{
			string(atlasdocker.ReadinessReady), string(atlasdocker.ReadinessNotReady), string(atlasdocker.ReadinessUnknown),
		}},
		{"readiness_reason", "ReadinessReason", "", []string{
			"",
			atlasdocker.ReadinessReasonExited, atlasdocker.ReadinessReasonOOMKilled,
			atlasdocker.ReadinessReasonRestarting, atlasdocker.ReadinessReasonUnhealthy,
			atlasdocker.ReadinessReasonTimeout, atlasdocker.ReadinessReasonHTTPStatus,
			atlasdocker.ReadinessReasonProxyUnavailable, atlasdocker.ReadinessReasonProbeUnavailable,
			atlasdocker.ReadinessReasonInvalidRouteMetadata, atlasdocker.ReadinessReasonNotOnNetwork,
			atlasdocker.ReadinessReasonDockerUnavailable, atlasdocker.ReadinessReasonCanceled,
			readinessReasonCheckerUnavailable,
		}},
		{"last_error_class", "ProxyStatus", "last_error_class", []string{
			proxyErrNone, proxyErrDockerUnavailable, proxyErrProxyMissing, proxyErrProxyUnmanaged,
			proxyErrProxyUnavailable, proxyErrTimeout, proxyErrSyncFailed,
		}},
		{"rollback", "StreamEvent", "rollback", []string{
			atlasdocker.RollbackRestored, atlasdocker.RollbackFailed,
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := slices.Sorted(slices.Values(enumOf(t, doc, tc.schema, tc.property)))
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Errorf("enum %s = %q, want %q", tc.name, got, want)
			}
		})
	}
}
