package console_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/console/sample"
)

func render(t *testing.T, p console.Page) string {
	t.Helper()
	b, err := console.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const quiet = "default-src 'none'; style-src 'self'; font-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'; require-trusted-types-for 'script'; trusted-types 'none'"

var ourScript = `<script type="module" src="` + console.Asset("console.js") + `"></script>`

func TestEveryPageHasItsPolicy(t *testing.T) {
	for _, s := range sample.All() {
		text, want := render(t, s.Page), quiet
		if s.Page.Scripts() {
			want += "; script-src 'self'; connect-src 'self'"
			if strings.Count(text, ourScript) != 1 {
				t.Errorf("%s: doesn't load the script once", s.Name)
			}
			text = strings.Replace(text, ourScript, "", 1)
		}
		if got := console.Policy(s.Page); got != want {
			t.Errorf("%s: %s", s.Name, got)
		}
		for _, never := range []string{" style=", "<style", "<script", "http-equiv", "ZgotmplZ"} {
			if strings.Contains(text, never) {
				t.Errorf("%s has %q", s.Name, never)
			}
		}
	}
}

// fill puts text into every string that a page has, however deep.
func fill(v reflect.Value, text string) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			fill(v.Elem(), text)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i), text)
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			fill(v.Index(i), text)
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(text)
		}
	}
}

// deepCopy leaves the samples as they are.
func deepCopy(v reflect.Value) reflect.Value {
	c := reflect.New(v.Type()).Elem()
	c.Set(v)
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			c = reflect.New(v.Type().Elem())
			c.Elem().Set(deepCopy(v.Elem()))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				c.Field(i).Set(deepCopy(v.Field(i)))
			}
		}
	case reflect.Slice:
		if !v.IsNil() {
			c = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			for i := range v.Len() {
				c.Index(i).Set(deepCopy(v.Index(i)))
			}
		}
	}
	return c
}

var elementRE = regexp.MustCompile(`<([a-z][a-z0-9]*)`)

// Whatever stands in any field, a page keeps its elements, and gets none that
// runs something.
func TestHostileTextIsText(t *testing.T) {
	for _, s := range sample.All() {
		page := deepCopy(reflect.ValueOf(s.Page)).Interface().(console.Page)
		fill(reflect.ValueOf(page).Elem(), sample.Awful)
		text := strings.Replace(render(t, page), ourScript, "", 1)
		if strings.ContainsAny(text, "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
			t.Errorf("%s: a name can turn the words after it around", s.Name)
		}
		if strings.Contains(text, "<script>alert") || strings.Contains(text, "</title></style>") || strings.Contains(text, `"' onload`) {
			t.Errorf("%s: not escaped", s.Name)
		}
		for _, attr := range regexp.MustCompile(`(?:href|action|src)="([^"]*)"`).FindAllStringSubmatch(text, -1) {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(attr[1])), "javascript:") {
				t.Errorf("%s: %s", s.Name, attr[0])
			}
		}
		for _, e := range elementRE.FindAllStringSubmatch(text, -1) {
			if e[1] == "script" || e[1] == "iframe" || e[1] == "object" || e[1] == "img" {
				t.Errorf("%s has <%s>", s.Name, e[1])
			}
		}
	}
}

func get(t *testing.T, path string) (*http.Response, []byte) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(console.AssetPattern, console.ServeAsset)
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, httptest.NewRequest("GET", path, nil))
	b, _ := io.ReadAll(rw.Result().Body)
	return rw.Result(), b
}

// Only a page that may load the script says what to follow.
func TestFollowing(t *testing.T) {
	f := console.Frame{Follow: console.Follow{Address: "/state", State: "0123", Busy: true}}
	if text := render(t, &console.Tryout{Frame: f}); !strings.Contains(text, `data-follow="/state" data-state="0123" data-busy>`) {
		t.Error(text)
	}
	f.Follow.Busy = false
	if text := render(t, &console.Tryout{Frame: f}); !strings.Contains(text, `data-state="0123">`) {
		t.Error(text)
	}
	for _, p := range []console.Page{&console.Tryout{}, &console.Secret{Frame: f}} {
		if text := render(t, p); strings.Contains(text, "data-follow") {
			t.Error(text)
		}
	}
}

func TestAssets(t *testing.T) {
	path := console.Asset("console.css")
	resp, css := get(t, path)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/css") {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	// A page of another release still gets its files, but nobody keeps them.
	resp, other := get(t, "/assets/0123456789abcdef/console.css")
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || !bytes.Equal(css, other) {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	if resp, _ := get(t, console.Asset("console.js")); resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllSubmatch(css, -1) {
		resp, b := get(t, strings.Replace(path, "console.css", string(m[1]), 1))
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "font/woff2" || !bytes.HasPrefix(b, []byte("wOF2")) {
			t.Errorf("%s: %d", m[1], resp.StatusCode)
		}
	}
	if resp, _ := get(t, strings.Replace(path, "console.css", "console.go", 1)); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
}
