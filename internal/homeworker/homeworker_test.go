package homeworker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

func TestAppsLife(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	c := e.docker.get("recipes")
	h := c.Order.HostConfig
	if c.Order.User != ordinary || h["ReadonlyRootfs"] != true || !has(h["CapDrop"], "ALL") || h["CapAdd"] != nil || !has(h["SecurityOpt"], "no-new-privileges") ||
		h["CgroupParent"] != slice || h["PidsLimit"] != 256.0 || h["Memory"] != h["MemorySwap"] || h["Memory"].(float64) < 1 || h["PortBindings"] != nil || h["Privileged"] != nil ||
		h["NetworkMode"] != "apps-home-recipes" || h["RestartPolicy"].(map[string]any)["Name"] != "no" || !has(h["Dns"], "1.1.1.1") || len(h["Binds"].([]any)) != 1 {
		t.Errorf("the container isn't confined: %v", h)
	}
	if n := e.docker.networks["apps-home-recipes"]; n["Options"].(map[string]any)["com.docker.network.bridge.name"] != bridge("recipes") {
		t.Errorf("the rule doesn't know the app's network: %v", n)
	}

	os.WriteFile(filepath.Join(e.dataDir("recipes"), "notes"), []byte("mine"), 0o600)
	d := e.publish("recipes", 2, "bad")
	if d.State != "failed" || !strings.Contains(d.Error, "code 3") || d.Output != "output" {
		t.Errorf("%+v", d)
	}
	if got := e.notes("recipes"); got != "mine" {
		t.Errorf("the data is %q after a version that didn't start", got)
	}
	if c := e.docker.get("recipes"); c == nil || !c.Running || c.Order.Labels[labelVersion] != "1" {
		t.Errorf("the old version doesn't run again: %+v", c)
	}
	if d := e.publish("recipes", 3, ""); d.State != "failed" || e.docker.get("recipes").Order.Labels[labelVersion] != "1" {
		t.Errorf("%+v", d)
	}
	if err := e.Deploy(t.Context(), "recipes", 3, strings.NewReader("")); err == nil {
		t.Error("a version was taken twice")
	}
	e.live("recipes", 4)
	if out, err := e.Rollback(t.Context(), "recipes", 1); err != nil || e.get(e.apps["recipes"]).Current != 1 {
		t.Error(out, err)
	}
	if _, err := e.Rollback(t.Context(), "recipes", 2); err == nil {
		t.Error("rolled back to a version that never worked")
	}
	if err := e.Stop(t.Context(), "recipes"); err != nil || e.docker.get("recipes") != nil {
		t.Error(err)
	}
	e.tend(t.Context())
	if e.docker.get("recipes") != nil {
		t.Error("a stopped app was started")
	}
	if err := e.Start(t.Context(), "recipes"); err != nil || e.docker.get("recipes") == nil {
		t.Error(err)
	}
	if err := e.Delete(t.Context(), "recipes"); err != nil || e.docker.get("recipes") != nil || e.docker.networks["apps-home-recipes"] != nil {
		t.Error(err)
	}
	if all, _ := filepath.Glob(e.path("trash", "recipes-*", "data", "notes")); len(all) != 1 {
		t.Error("the data of a deleted app is gone")
	}
}

// A process that ends in the middle of a deployment leaves the app as it was before.
func TestInterruptedDeployment(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	os.WriteFile(filepath.Join(e.dataDir("recipes"), "notes"), []byte("mine"), 0o600)
	x := e.apps["recipes"]
	if err := e.copyData(t.Context(), "recipes"); err != nil {
		t.Fatal(err)
	}
	e.update(x, func(a *App) {
		a.Last = 2
		a.Versions[2] = &Version{Image: "good"}
		a.Pending = &Pending{Version: 2, Copied: true}
	})
	os.WriteFile(filepath.Join(e.dataDir("recipes"), "notes"), []byte("half"), 0o600)
	e.restart(e.port)
	e.tend(t.Context())
	if a := e.get(e.apps["recipes"]); e.notes("recipes") != "mine" || a.Pending != nil || e.docker.get("recipes").Order.Labels[labelVersion] != "1" {
		t.Errorf("%q %+v", e.notes("recipes"), a)
	}
	if d, _ := e.deployment("recipes", 2); d.State != "failed" {
		t.Errorf("%+v", d)
	}
}

func TestOrdersSayNoMoreThanTheyMay(t *testing.T) {
	e := setup(t)
	for _, q := range []string{"memory_mb=4096", "owner=3", "privileged=1", "data_mb=0"} {
		if code, _ := e.ask("PUT", "/v1/apps/recipes/deployments/1?"+q, "x"); code != 400 {
			t.Errorf("%s: %d", q, code)
		}
	}
	if code, _ := e.ask("PUT", "/v1/apps/recipes/secrets", `{"revision":1,"secrets":{},"mounts":["/"]}`); code != 400 {
		t.Error("an unknown field was taken: ", code)
	}
	if code, body := e.ask("PUT", "/v1/apps/recipes/secrets", `{"revision":1,"secrets":{}}`); code != 200 {
		t.Error("control: ", code, body)
	}
	for _, path := range []string{"/v1/apps/recipes/limits", "/v1/apps/recipes/secrets/KEY", "/v1/firewall"} {
		if code, _ := e.ask("PUT", path, `{}`); code != 404 && code != 405 {
			t.Errorf("%s: %d", path, code)
		}
	}
	for _, name := range []string{"..", "a%2Fb", "UPPER", "x%3Fforce=1"} {
		if code, _ := e.ask("PUT", "/v1/apps/"+name+"/deployments/1", "x"); code < 300 {
			t.Errorf("an app named %s was taken", name)
		}
	}
	if code, body := e.ask("PUT", "/v1/apps/recipes/deployments/1", "x"); code != 202 {
		t.Error("control: ", code, body)
	}
}

func TestNoRuleNoApps(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.tend(t.Context())
	if e.docker.get("recipes").ID != first {
		t.Fatal("control: an app was started again for no reason")
	}

	// Somebody else's firewall removed it. What the app opened meanwhile must end.
	e.nft.text = ""
	e.tend(t.Context())
	if c := e.docker.get("recipes"); c.ID == first || !c.Running || e.nft.text == "" {
		t.Errorf("the rule was away, and the app goes on: %+v", c)
	}
	e.nft.text += "changed"
	before := e.docker.get("recipes").ID
	e.tend(t.Context())
	if strings.HasSuffix(e.nft.text, "changed") || e.docker.get("recipes").ID == before {
		t.Error("a changed rule was left")
	}

	e.nft.broken = true
	e.tend(t.Context())
	if e.docker.get("recipes") != nil {
		t.Error("an app runs without the rule")
	}
	if err := e.Start(t.Context(), "recipes"); err == nil {
		t.Error("an app was started without the rule")
	}
	if d := e.publish("recipes", 2, "good"); d.State != "failed" || !strings.Contains(d.Error, "firewall") {
		t.Errorf("%+v", d)
	}
	e.nft.broken = false
	e.forgive(e.apps["recipes"])
	e.tend(t.Context())
	if c := e.docker.get("recipes"); c == nil || !c.Running {
		t.Error("the rule is back, and the app isn't")
	}
}

func TestAnAppThatKeepsDying(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	x := e.apps["recipes"]
	for i := range maxDeaths {
		c := e.docker.get("recipes")
		if c == nil || !c.Running {
			t.Fatalf("not running after %d deaths", i)
		}
		c.Running, c.Code = false, 7
		e.tend(t.Context())
		e.tend(t.Context()) // the same death counts once
		if x.use.next = (e.began); i < maxDeaths-1 {
			e.tend(t.Context())
		}
	}
	a := e.get(x)
	if !a.Crashed || !a.Stopped || e.docker.get("recipes") != nil {
		t.Fatalf("%+v", a)
	}
	if last := a.Events[len(a.Events)-1]; last.Kind != "crashes" || a.Events[0].Kind != "exited" || a.Events[0].Value != 7 || len(a.Events) != maxDeaths+1 {
		t.Errorf("%+v", a.Events)
	}
	if code, body := e.ask("GET", "/v1/apps/recipes/logs", ""); code != 200 || !strings.Contains(body, "output") {
		t.Error(code, body)
	}
	if err := e.Start(t.Context(), "recipes"); err != nil || e.get(x).Crashed {
		t.Error(err)
	}
}

func TestDataThatIsTooLarge(t *testing.T) {
	e := setup(t)
	e.config("[limits]\napp_data_mb = 1\n")
	if err := e.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.live("recipes", 1)
	e.live("other", 1)
	os.WriteFile(filepath.Join(e.dataDir("recipes"), "big"), make([]byte, 3<<20), 0o600)
	e.look(t.Context())
	if a := e.get(e.apps["recipes"]); !a.Crashed || a.Events[0].Kind != "data" || a.Events[0].Value != 1 {
		t.Errorf("%+v", a)
	}
	if a := e.get(e.apps["other"]); a.Crashed {
		t.Error("another app was stopped too")
	}
	_, body := e.ask("GET", "/v1/usage", "")
	var u struct {
		Apps []struct {
			Name   string
			Data   int64
			Limits struct {
				DataMB int64 `json:"data_mb"`
			}
		}
	}
	if json.Unmarshal([]byte(body), &u); len(u.Apps) != 2 || u.Apps[1].Data < 1<<20 || u.Apps[1].Limits.DataMB != 1 {
		t.Error(body)
	}
}

// Its own processes end for memory without Docker saying a word of it.
func TestWhatTheKernelCounts(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	dir := filepath.Join(e.set.Cgroups, slice, "docker-"+e.docker.get("recipes").ID+".scope")
	os.MkdirAll(dir, 0o700)
	write := func(file, text string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func() (all string) {
		for _, x := range e.get(e.apps["recipes"]).Events {
			all += x.Kind + " "
		}
		return all
	}
	write("memory.current", "5000\n")
	write("memory.stat", "inactive_file 1000\n")
	write("memory.events", "oom 1\noom_kill 1\n")
	e.look(t.Context())
	e.look(t.Context())
	if kinds() != "memory " || e.apps["recipes"].use.memory != 4000 {
		t.Errorf("%q %d", kinds(), e.apps["recipes"].use.memory)
	}
	write("pids.events", "max 9\n")
	e.look(t.Context())
	if kinds() != "memory pids " {
		t.Errorf("%q", kinds())
	}
}

func TestMeasure(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b")
	os.MkdirAll(deep, 0o700)
	os.Symlink("/", filepath.Join(deep, "root"))
	os.WriteFile(filepath.Join(deep, "x"), make([]byte, 1<<20), 0o600)
	os.Truncate(filepath.Join(deep, "x"), 1<<40) // mostly a hole
	size, files, err := measure(dir, 1<<62, 1<<62)
	if err != nil || size < 1<<20 || size > 2<<20 || files != 4 {
		t.Error(size, files, err)
	}
	if _, files, _ := measure(dir, 1<<62, 1); files != 2 {
		t.Error("it didn't stop: ", files)
	}
}

func TestOwnersFile(t *testing.T) {
	c, err := ParseConfig(Example)
	if d, _ := ParseConfig(""); err != nil || fmt.Sprint(c) != fmt.Sprint(d) {
		t.Errorf("the example isn't the defaults: %+v %v", c, err)
	}
	c, err = ParseConfig("[limits]\nmemory_mb = 2_000 # two\nprocessors = 1.5\n[firewall]\nenabled = false\n[[firewall.allow]]\napp = \"print-queue\"\nto = \"192.0.2.10:631\"\n[[firewall.allow]]\nto = \"192.0.2.11:80\"\napp = \"cam\"\n")
	if err != nil || c.MemoryMB != 2000 || c.Processors != 1.5 || c.Firewall || !c.Updates || len(c.Allow) != 2 || c.Allow[0] != (Allow{"print-queue", netip.MustParseAddrPort("192.0.2.10:631")}) {
		t.Errorf("%+v %v", c, err)
	}
	if c, err = ParseConfig("[updates]\nenabled = false\n[firewall]\nenabled = true\n"); err != nil || c.Updates || !c.Firewall {
		t.Errorf("%+v %v", c, err)
	}
	for _, bad := range []string{
		"[updates]\nenabled = no", "[firewall]\nenable = false", "enabled = false", "[firewall]\nenabled = no", "[firewall]\nenabled = false\nenabled = true", "[firewall]\n[firewall]",
		"[limits]\nmemory_mb = -1", "[limits]\nmemory_mb = lots", "[limits]\nmemory_mb = 5", "[limits]\nprocessors = NaN", "[limits]\napp_memory_mb = 0", "[nothing]", "what", "[limits]\ndisk_gb =",
		"[[firewall.allow]]\napp = \"cam\"", "[[firewall.allow]]\napp = \"cam\"\nto = \"192.0.2.1\"", "[[firewall.allow]]\napp = \"cam\"\nto = \"printer:631\"",
		"[[firewall.allow]]\napp = \"cam\"\nto = \"0.0.0.0:80\"", "[[firewall.allow]]\napp = \"cam\"\nto = \"192.0.2.0/24:80\"", "[[firewall.allow]]\napp = \"a b\"\nto = \"192.0.2.1:80\"",
		"[[firewall.allow]]\napp = cam\nto = \"192.0.2.1:80\"", "[[firewall.allow]]\napp = \"cam\"\nto = \"192.0.2.1:0\"",
	} {
		if c, err := ParseConfig(bad); err == nil {
			t.Errorf("taken: %q as %+v", bad, c)
		}
	}
}

func TestReload(t *testing.T) {
	e := setup(t)
	printer := "[[firewall.allow]]\napp = \"cam\"\nto = \"192.0.2.10:631\"\n"
	e.live("cam", 1)
	e.live("other", 1)
	ids := func() string { return e.docker.get("cam").ID + " " + e.docker.get("other").ID }
	reload := func(text string) error { e.config(text); return e.Reload(t.Context()) }
	opened := func() bool {
		return strings.Contains(e.nft.text, `iifname "`+bridge("cam")+`" meta l4proto tcp ct original ip daddr 192.0.2.10 ct original proto-dst 631 accept`)
	}

	before := ids()
	if err := reload(printer); err != nil || !opened() || ids() != before {
		t.Error("an exception: ", err, e.nft.text)
	}
	rule := e.nft.text
	if err := reload(printer + "enabled = yes"); err == nil || !strings.Contains(err.Error(), "line 4") || e.nft.text != rule || ids() != before {
		t.Error("a mistake: ", err)
	}
	if os.Chmod(e.set.File, 0o666); e.Reload(t.Context()) == nil {
		t.Error("a file that anybody can write was taken")
	}
	os.Chmod(e.set.File, 0o644)
	cam, other, _ := strings.Cut(before, " ")
	if err := reload(""); err != nil || opened() || e.docker.get("cam").ID == cam || e.docker.get("other").ID != other {
		t.Error("what an app had open must end with its exception, and only that app: ", err)
	}

	// A later app of that name is another one, until the owner says it again.
	reload(printer)
	if s := e.state(); s.Apps[0].Exceptions != 1 || s.Apps[1].Exceptions != 0 || !s.Firewall {
		t.Errorf("%+v", s)
	}
	if err := e.Delete(t.Context(), "cam"); err != nil || opened() {
		t.Error("an exception outlived its app: ", err)
	}
	e.live("cam", 1)
	e.Reload(t.Context())
	e.restart(e.port)
	e.tend(t.Context())
	if opened() {
		t.Error("a later app inherited the exception")
	}
	reload("")
	if reload(printer); !opened() {
		t.Error("the owner can't give it again")
	}

	if err := reload("[firewall]\nenabled = false\n"); err != nil || !strings.Contains(e.nft.text, `iifname "apph-*" accept`) || !strings.Contains(e.nft.text, `iifname "apph-build" goto internet`) || !strings.Contains(e.nft.text, `iifname "apph-build" drop`) {
		t.Error("turned off for apps, not for builds: ", err, e.nft.text)
	}
	before = ids()
	if reload(""); ids() == before {
		t.Error("what apps opened without the rule goes on")
	}
}

func TestSecrets(t *testing.T) {
	e := setup(t)
	m := NewMember(e.Worker)
	public, err := m.secretsKey()
	if again, _ := m.secretsKey(); err != nil || again != public {
		t.Fatal("the key changes: ", err)
	}
	key, err := sealed.ParsePublicKey([]byte(public))
	if err != nil {
		t.Fatal(err)
	}
	set := func(revision int64, app, value string) *sealed.Set {
		b, err := sealed.Seal(key, app, "TOKEN", []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return &sealed.Set{Revision: revision, Secrets: map[string]sealed.Secret{"TOKEN": {Key: sealed.KeyID(key.Bytes()), Sealed: b}}}
	}
	one := set(1, "recipes", "first")
	if problem, err := e.SetSecrets(t.Context(), "recipes", one); problem != nil || err != nil {
		t.Fatal(problem, err)
	}
	e.live("recipes", 1)
	env := func() string { return strings.Join(e.docker.get("recipes").Order.Env, " ") }
	if env() != "PORT=8080 TOKEN=first" {
		t.Error(env())
	}
	if problem, err := e.SetSecrets(t.Context(), "recipes", set(2, "recipes", "second")); problem != nil || err != nil || !strings.HasSuffix(env(), "TOKEN=second") {
		t.Error(problem, err, env())
	}
	for what, bad := range map[string]*sealed.Set{"an old one": one, "another app's": set(3, "other", "x"), "one with a NUL": set(3, "recipes", "\x00")} {
		if _, err := e.SetSecrets(t.Context(), "recipes", bad); err == nil {
			t.Error("taken: ", what)
		}
	}
	b, _ := os.ReadFile(e.sealedFile("recipes"))
	if bytes.Contains(b, []byte("second")) {
		t.Error("a secret is on the disk as it is")
	}
	if s := e.state(); s.Apps[0].SecretsRevision != 2 || len(s.Keys) != 1 || len(s.Apps[0].Secrets) != 1 {
		t.Errorf("%+v", s)
	}
}

func TestNobodyIsRoot(t *testing.T) {
	for _, x := range [][3]string{{"1000", "1000", "1000:1000"}, {"1000", "", "1000:1000"}, {"1000", "0", "1000:1000"}, {"1000", "root", "1000:1000"}, {"0", "0", ordinary}, {"0", "1000", ordinary}, {"00", "", ordinary}, {"node", "", ""}, {"-1", "", ""}, {"4294967296", "", ""}} {
		if got := numbers(x[0], x[1]); got != x[2] {
			t.Errorf("%s:%s runs as %q", x[0], x[1], got)
		}
	}
}

func TestComputersThatCantConfine(t *testing.T) {
	for key, bad := range map[string]any{"MemoryLimit": false, "PidsLimit": false, "CgroupVersion": "1", "CgroupDriver": "cgroupfs", "SecurityOptions": []string{"name=seccomp", "name=rootless"}, "OSType": "windows"} {
		t.Run(key, func(t *testing.T) {
			e := setup(t)
			if err := e.ready(t.Context()); err != nil {
				t.Fatal("control: ", err)
			}
			e.fit = false
			e.docker.info[key] = bad
			if d := e.publish("recipes", 1, "good"); d.State != "failed" {
				t.Errorf("with %v an app ran", bad)
			}
		})
	}
}

func TestVisits(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	visit := func(host string) (int, string) {
		r := httptest.NewRequest("GET", "/page", nil)
		r.Host = host
		r.Header.Set("X-Apps-User", "anna")
		rw := httptest.NewRecorder()
		e.Visits().ServeHTTP(rw, r)
		return rw.Code, rw.Body.String()
	}
	if code, body := visit("recipes.apps.example.com"); code != 200 || body != "recipes.apps.example.com /page anna" {
		t.Error(code, body)
	}
	if code, _ := visit("other.apps.example.com"); code != 503 {
		t.Error(code)
	}
	x := e.apps["recipes"]
	for range maxVisits {
		x.visits <- struct{}{}
	}
	if code, _ := visit("recipes.apps.example.com"); code != 503 {
		t.Error("more visits than an app may have: ", code)
	}
	for range maxVisits {
		<-x.visits
	}
	e.Stop(t.Context(), "recipes")
	if code, _ := visit("recipes.apps.example.com"); code != 503 {
		t.Error(code)
	}
}

func TestPrepared(t *testing.T) {
	e := setup(t)
	make := func(change func(map[string]string)) *bytes.Buffer {
		files := map[string]string{"name": "golang:1.27-alpine", "oci-layout": `{"imageLayoutVersion":"1.0.0"}`}
		blob := func(s string) string {
			d := fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
			files["blobs/sha256/"+d] = s
			return "sha256:" + d
		}
		manifest := blob(fmt.Sprintf(`{"config":{"digest":%q},"layers":[{"digest":%q}]}`, blob("{}"), blob("layer")))
		files["index.json"] = fmt.Sprintf(`{"manifests":[{"digest":%q}]}`, manifest)
		change(files)
		var b bytes.Buffer
		out := tar.NewWriter(&b)
		for name, s := range files {
			out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "./" + name, Size: int64(len(s)), Mode: 0o644})
			out.Write([]byte(s))
		}
		out.Close()
		return &b
	}
	if err := Unpack(make(func(map[string]string) {}), e.path("prepared")); err != nil {
		t.Fatal(err)
	}
	installed := func() int { all, _ := filepath.Glob(e.path("prepared", "*", "digest")); return len(all) }
	if installed() != 1 {
		t.Error("it isn't where builds look")
	}
	layer := fmt.Sprintf("blobs/sha256/%x", sha256.Sum256([]byte("layer")))
	for what, change := range map[string]func(map[string]string){
		"damaged":    func(f map[string]string) { f[layer] = "other" },
		"incomplete": func(f map[string]string) { delete(f, layer) },
		"no name":    func(f map[string]string) { delete(f, "name") },
		"odd name":   func(f map[string]string) { f["name"] = "a:1 --opt x" },
		"outside":    func(f map[string]string) { f["../x"] = "" },
	} {
		if err := Unpack(make(change), e.path("prepared")); err == nil {
			t.Error("taken: ", what)
		}
	}
	if installed() != 1 {
		t.Error("a bad one replaced the good one")
	}
}

func TestCommands(t *testing.T) {
	e := setup(t)
	m := NewMember(e.Worker)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	socket := filepath.Join(filepath.Dir(e.set.Dir), "run", "c.sock")
	go m.Serve(ctx, socket)
	command := func(name string, args map[string]string) (string, error) {
		var out bytes.Buffer
		var err error
		for range 100 {
			if _, err = os.Stat(socket); err == nil {
				break
			}
		}
		err = Command(ctx, socket, name, args, &out)
		return out.String(), err
	}
	none := map[string]string{}
	for range 200 {
		if _, err := command("status", none); err == nil {
			break
		}
	}
	e.live("recipes", 1)
	if out, err := command("status", none); err != nil || !strings.Contains(out, "App recipes: running, version 1") || !strings.Contains(out, "Connection: none") {
		t.Error(out, err)
	}
	// What an update asks: also while something is built.
	if out, err := command("about", none); err != nil || out != `{"version":"test","connected":false,"busy":false}`+"\n" {
		t.Errorf("%q %v", out, err)
	}
	e.builds.Lock()
	if out, _ := command("about", none); !strings.Contains(out, `"busy":true`) {
		t.Error("it can be ended while it builds: ", out)
	}
	e.builds.Unlock()
	e.mu.Lock()
	deploy := e.apps["recipes"].deploy
	before := deploy.State
	deploy.State = "starting"
	e.mu.Unlock()
	if out, _ := command("about", none); !strings.Contains(out, `"busy":true`) {
		t.Error("it can be ended while it starts an app: ", out)
	}
	e.mu.Lock()
	deploy.State = before
	e.mu.Unlock()
	m.link = map[string]error{"orders": nil, "visits": errNotYet}
	if out, _ := command("about", none); !strings.Contains(out, `"connected":false`) {
		t.Error("half a connection is one: ", out)
	}
	m.link["visits"] = nil
	if out, _ := command("about", none); !strings.Contains(out, `"connected":true`) {
		t.Error(out)
	}
	m.link = map[string]error{}
	// And what it tells of one, here and to the platform.
	files.WriteJSON(e.path(UpdateFile), map[string]string{"waiting": "1.2.0", "failed": "x"})
	e.config("[updates]\nenabled = false\n")
	command("reload", none)
	if out, _ := command("status", none); !strings.Contains(out, "Updates: turned off") || !strings.Contains(out, "1.2.0 is waiting") {
		t.Error(out)
	}
	if u := e.state().Update; u == nil || *u != (Update{Waiting: "1.2.0"}) {
		t.Errorf("%+v", u)
	}
	os.Remove(e.path(UpdateFile))
	if u := e.state().Update; u != nil {
		t.Errorf("%+v", u)
	}

	e.config("[firewall]\nenabled = maybe\n")
	if _, err := command("reload", none); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Error(err)
	}
	e.config("")
	if out, err := command("reload", none); err != nil || out == "" {
		t.Error(out, err)
	}
	if info, _ := os.Stat(socket); info.Mode().Perm() != 0o600 {
		t.Error("others can give commands: ", info.Mode())
	}

	// A trial build that fails tells why, however much that is.
	e.make = func(_ context.Context, _ string, log io.Writer) (*Version, error) {
		io.WriteString(log, strings.Repeat("a line of the log\n", 400)+"the last line")
		return nil, errBuilder
	}
	if out, err := command("check", none); err == nil || !strings.Contains(err.Error(), errBuilder.Error()) || !strings.Contains(err.Error(), "the last line") || !strings.Contains(out, "Building") {
		t.Error(out, err)
	}

	// Connecting: a refused code leaves nothing behind.
	e.make = func(context.Context, string, io.Writer) (*Version, error) {
		return &Version{Image: "good"}, nil
	}
	said := make(chan map[string]any, 3)
	console := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var about map[string]any
		json.NewDecoder(r.Body).Decode(&about)
		said <- about
		if about["code"] != "good" {
			http.Error(rw, "This code doesn't work.", 400)
			return
		}
		json.NewEncoder(rw).Encode(map[string]any{"id": "0123", "relay": "http://127.0.0.1:1", "publisher": make([]byte, 32)})
	}))
	defer console.Close()
	if _, err := command("connect", map[string]string{"console": console.URL, "code": "bad", "name": "attic"}); err == nil || !strings.Contains(err.Error(), "doesn't work") {
		t.Error(err)
	}
	if out, err := command("connect", map[string]string{"console": console.URL, "code": "good", "name": "attic"}); err != nil || !strings.Contains(out, "confirm") {
		t.Error(out, err)
	}
	refused, first := <-said, <-said
	if refused["identity"] == first["identity"] || refused["key"] == first["key"] {
		t.Error("keys that the console may have taken are used again")
	}
	if first["name"] != "attic" || first["key"] == "" {
		t.Error(first)
	}
	if _, err := command("connect", map[string]string{"console": console.URL, "code": "good", "name": "attic"}); err == nil {
		t.Error("connected twice")
	}
	e.docker.mu.Lock()
	e.docker.stuck = true
	e.docker.mu.Unlock()
	if out, err := command("disconnect", none); err == nil {
		t.Error("disconnected, and an app is still there: ", out)
	}
	if out, _ := command("status", none); strings.Contains(out, ": connected") {
		t.Error("it says that it is connected: ", out)
	}
	e.docker.mu.Lock()
	e.docker.stuck = false
	e.docker.mu.Unlock()
	// A build that runs ends with it.
	e.builds.Lock()
	e.mu.Lock()
	e.stop = func(error) { e.builds.Unlock() }
	e.mu.Unlock()
	if out, err := command("disconnect", none); err != nil || e.docker.get("recipes") != nil {
		t.Error(out, err)
	}
	if !e.builds.TryLock() {
		t.Fatal("a build goes on")
	}
	e.builds.Unlock()
	e.mu.Lock()
	e.stop = nil
	e.mu.Unlock()
	if _, err := command("connect", map[string]string{"console": console.URL, "code": "good", "name": "attic"}); err != nil {
		t.Error(err)
	}
	if third := <-said; third["identity"] == first["identity"] || third["key"] == first["key"] {
		t.Error("a computer that was disconnected comes back with its old keys")
	}
	m.close()
}

// Before the copy of the data was complete, the new version hadn't started, so the
// data is as it was.
func TestInterruptedBeforeTheCopy(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	os.WriteFile(filepath.Join(e.dataDir("recipes"), "notes"), []byte("mine"), 0o600)
	e.update(e.apps["recipes"], func(a *App) { a.Pending = &Pending{Version: 2} })
	os.MkdirAll(e.copyDir("recipes"), 0o700) // half a copy
	e.restart(e.port)
	e.tend(t.Context())
	if a := e.get(e.apps["recipes"]); e.notes("recipes") != "mine" || a.Pending != nil || e.docker.get("recipes") == nil {
		t.Errorf("%q %+v", e.notes("recipes"), a)
	}
}

// What a build had open when the rule was away stays open, so it has to end.
func TestARuleThatWasAwayEndsTheBuild(t *testing.T) {
	e := setup(t)
	e.tend(t.Context())
	var why error
	e.stop, e.building = func(err error) { why = err }, true
	if e.guard(t.Context()); why != nil {
		t.Error("control: the rule was there: ", why)
	}
	e.nft.text = ""
	if err := e.guard(t.Context()); err != nil || !errors.Is(why, errGone) {
		t.Error(err, why)
	}
}

// The rule knows an app by its network's bridge.
func TestANetworkThatIsntOurs(t *testing.T) {
	e := setup(t)
	e.docker.networks["apps-home-recipes"] = map[string]any{"Driver": "bridge", "Options": map[string]string{"com.docker.network.bridge.name": "br-other"}}
	if d := e.publish("recipes", 1, "good"); d.State != "failed" || !strings.Contains(d.Error, "isn't ours") || e.docker.get("recipes") != nil {
		t.Errorf("%+v", d)
	}
}

func TestTheOwnersDisk(t *testing.T) {
	e := setup(t)
	e.config("[limits]\ndisk_gb = 2")
	if err := e.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.cache = 2 << 30
	if err := e.needRoom(t.Context()); err != nil {
		t.Error("control: ", err)
	}
	// A build that was ended can't tidy up after itself. Nobody else would.
	e.cache++
	e.live("recipes", 1)
	if e.cache != 0 {
		t.Error("the cache of builds wasn't emptied: ", e.cache)
	}
	e.update(e.apps["recipes"], func(a *App) { a.Versions[1].Size = 2<<30 + 1 })
	if err := e.Deploy(t.Context(), "recipes", 2, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "its owner allows") {
		t.Error(err)
	}
}

func TestOwnersFileIsTheirs(t *testing.T) {
	e := setup(t)
	e.config("")
	if _, err := ReadConfig(e.set.File); err != nil {
		t.Error("control: ", err)
	}
	os.Chmod(e.set.File, 0o664)
	if _, err := ReadConfig(e.set.File); err == nil {
		t.Error("took a file that others can write")
	}
}

// An app can have any name that appRE takes.
func TestNoAppHasOurNames(t *testing.T) {
	for _, name := range []string{buildContainer, lookContainer} {
		if app := strings.TrimPrefix(name, containerName("")); appRE.MatchString(app) {
			t.Errorf("an app named %s would have the container and network %s", app, name)
		}
	}
}

// Apps outlive this program, so a new one finds them running.
func TestANewProcessWithoutTheRule(t *testing.T) {
	for _, unfit := range []bool{false, true} {
		t.Run(fmt.Sprint("unfit ", unfit), func(t *testing.T) {
			e := setup(t)
			e.live("recipes", 1)
			watch := func(until func() bool) bool {
				e.set.Every = 10 * time.Millisecond
				e.restart(e.port)
				ctx, stop := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { defer close(done); e.Watch(ctx) }()
				defer func() { stop(); <-done }()
				for range 100 {
					if time.Sleep(10 * time.Millisecond); until() {
						return true
					}
				}
				return false
			}
			gone := func() bool { return e.docker.get("recipes") == nil }
			e.docker.mu.Lock()
			e.docker.info["MemoryLimit"] = !unfit
			e.docker.mu.Unlock()
			if watch(gone) {
				t.Error("control: the rule can be loaded, and the app was stopped")
			}
			e.nft.mu.Lock()
			e.nft.text, e.nft.broken = "", true
			e.nft.mu.Unlock()
			if !watch(gone) {
				t.Error("an app goes on without the rule")
			}
		})
	}
}

func TestANewProcessFindsAFrozenApp(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	c := e.docker.get("recipes")
	c.Paused = true // an export was cut off
	e.restart(e.port)
	e.tend(t.Context())
	if now := e.docker.get("recipes"); now != c || c.Paused || e.apps["recipes"].addr == "" {
		t.Errorf("%+v", now)
	}
}

// What an earlier process was in the middle of.
func TestANewProcessTidiesUp(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	e.docker.containers[buildContainer] = &fakeContainer{ID: "build", Running: true}
	e.docker.images = []map[string]any{
		{"Id": "good", "RepoTags": []string{"apps-home/recipes:1"}},
		{"Id": "half", "RepoTags": []string{"apps-home/recipes:2"}},
		{"Id": "gone", "RepoTags": []string{"apps-home/deleted:7", "the-owners:own"}},
		{"Id": "nameless"},
	}
	e.docker.containers[lookContainer] = &fakeContainer{ID: "look"}
	e.restart(e.port)
	e.builds.Lock() // a build of this process
	if e.tidy(t.Context()); e.docker.containers[buildContainer] == nil {
		t.Error("it ended a build of its own")
	}
	e.builds.Unlock()
	e.tidy(t.Context())
	if e.docker.containers[buildContainer] != nil || e.docker.containers[lookContainer] != nil {
		t.Error("a build goes on, without its limits")
	}
	if err := e.sweepImages(t.Context()); err != nil {
		t.Error(err)
	}
	if got := strings.Join(e.docker.removed, " "); got != "apps-home/recipes:2 apps-home/deleted:7 nameless" {
		t.Errorf("removed %q", got)
	}
	e.docker.containers[buildContainer] = &fakeContainer{ID: "build", Running: true}
	if e.tidy(t.Context()); e.docker.containers[buildContainer] == nil {
		t.Error("it tidies up again")
	}
}

// Removing images can take long. The rule doesn't wait for it.
func TestTheRuleComesBeforeImages(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.nft.text = ""
	e.docker.images = []map[string]any{{"Id": "nameless"}}
	e.docker.slow = make(chan struct{})
	e.set.Every = 10 * time.Millisecond
	e.restart(e.port)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Watch(ctx) }()
	for range 2 { // while the images are being removed too
		for range 200 {
			if c := e.docker.get("recipes"); c != nil && c.ID != first {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		c := e.docker.get("recipes")
		if c == nil || c.ID == first {
			t.Error("the app goes on with what it opened while the rule was away")
			break
		}
		first = c.ID
		e.nft.mu.Lock()
		e.nft.text = ""
		e.nft.mu.Unlock()
	}
	close(e.docker.slow)
	stop()
	<-done
}

// The process ends after it has loaded the rule again, and before the apps were started
// again.
func TestTheNextProcessKnowsWhoMustStartAgain(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.nft.text = ""
	if err := e.guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.restart(e.port)
	e.tend(t.Context())
	second := e.docker.get("recipes").ID
	if second == first {
		t.Error("the app goes on with what it opened while the rule was away")
	}
	e.restart(e.port)
	e.tend(t.Context())
	if e.docker.get("recipes").ID != second {
		t.Error("it was started again twice")
	}
}

func TestSecretsThatCantBeRead(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	c := e.docker.get("recipes")
	os.WriteFile(e.sealedFile("recipes"), []byte("{"), 0o600)
	c.Paused = true
	e.restart(e.port)
	e.tend(t.Context())
	if e.docker.get("recipes") != c || c.Paused || e.apps["recipes"].addr == "" {
		t.Error("the app that runs can't be visited")
	}
	e.nft.text = ""
	e.tend(t.Context())
	if e.docker.get("recipes") != nil {
		t.Error("the app goes on with what it opened while the rule was away")
	}
}

// Who waits for another look at the rule has its time still before it.
func TestWaitingForTheRule(t *testing.T) {
	e := setup(t)
	e.fence.within = 50 * time.Millisecond
	e.fence.run = func(ctx context.Context, in string, args ...string) (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return e.nft.run(ctx, in, args...)
	}
	e.fence.mu.Lock()
	time.AfterFunc(200*time.Millisecond, e.fence.mu.Unlock)
	if err := e.guard(t.Context()); err != nil {
		t.Error(err)
	}
}

// It can take long until a build runs, as the builder has to be downloaded first.
func TestEndingABuildBeforeItRuns(t *testing.T) {
	e := setup(t)
	e.make = e.build
	e.docker.slow = make(chan struct{})
	defer close(e.docker.slow)
	if err := e.Deploy(t.Context(), "recipes", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		e.mu.Lock()
		there := e.stop != nil
		e.mu.Unlock()
		if there {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	began := time.Now()
	e.endBuild(t.Context(), errors.New("nobody wants it"))
	if took := time.Since(began); took > 5*time.Second {
		t.Error("it took ", took)
	}
	for range 200 {
		if d, _ := e.deployment("recipes", 1); d.done() {
			if d.Error != "nobody wants it" {
				t.Error(d.Error)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the deployment goes on")
}

// Secrets were replaced, and the process ended before the app was.
func TestANewProcessSeesOldSecrets(t *testing.T) {
	e := setup(t)
	m := NewMember(e.Worker)
	public, err := m.secretsKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealed.ParsePublicKey([]byte(public))
	if err != nil {
		t.Fatal(err)
	}
	seal := func(revision int64, value string) *sealed.Set {
		b, err := sealed.Seal(key, "recipes", "TOKEN", []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return &sealed.Set{Revision: revision, Secrets: map[string]sealed.Secret{"TOKEN": {Key: sealed.KeyID(key.Bytes()), Sealed: b}}}
	}
	if _, err := e.SetSecrets(t.Context(), "recipes", seal(1, "leaked")); err != nil {
		t.Fatal(err)
	}
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.tend(t.Context())
	if e.docker.get("recipes").ID != first {
		t.Fatal("control: started again for no reason")
	}
	if err := files.WriteJSON(e.sealedFile("recipes"), seal(2, "fresh")); err != nil {
		t.Fatal(err)
	}
	e.restart(e.port)
	e.tend(t.Context())
	if c := e.docker.get("recipes"); !slices.Contains(c.Order.Env, "TOKEN=fresh") {
		t.Errorf("it runs with %q", c.Order.Env)
	}
	// Running with the old ones is better than not at all.
	before := e.docker.get("recipes").ID
	files.WriteJSON(e.sealedFile("recipes"), &sealed.Set{Revision: 3, Secrets: map[string]sealed.Secret{"TOKEN": {Key: "lost"}}})
	e.tend(t.Context())
	if c := e.docker.get("recipes"); c == nil || c.ID != before {
		t.Error("an app was stopped because its secrets can't be opened")
	}
}

// The file is read again while an app starts with what was in it before.
func TestReloadDuringAStart(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	e.limit = func(context.Context, int64, float64) error { return nil }
	normal, once := e.fence.run, false
	e.config("[limits]\napp_memory_mb = 100")
	e.fence.run = func(ctx context.Context, in string, args ...string) (string, error) {
		// The last look at the rule, when the container has been made.
		if c := e.docker.get("recipes"); !once && c != nil && !c.Running {
			once = true
			c, _ := ReadConfig(e.set.File)
			e.mu.Lock()
			e.Worker.config = c
			e.mark(e.apps["recipes"], true)
			e.mu.Unlock()
		}
		return normal(ctx, in, args...)
	}
	if err := e.Start(t.Context(), "recipes"); err != nil || !once {
		t.Fatal(err, once)
	}
	e.tend(t.Context())
	if got := e.docker.get("recipes").Order.HostConfig["Memory"]; got != 100.0*(1<<20) {
		t.Errorf("it has %v of memory", got)
	}
}

// Who waits to look at the rule takes what it should be then, not what it was before.
func TestAnOldRuleDoesntComeBack(t *testing.T) {
	e := setup(t)
	e.tend(t.Context())
	e.fence.mu.Lock()
	done := make(chan struct{})
	go func() { defer close(done); e.guard(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	e.mu.Lock()
	c := *e.Worker.config
	c.Allow = []Allow{{App: "recipes", To: netip.MustParseAddrPort("192.0.2.10:631")}}
	e.Worker.config = &c
	e.mu.Unlock()
	e.fence.mu.Unlock()
	<-done
	if !strings.Contains(e.nft.text, "192.0.2.10") {
		t.Error("the rule is the old one")
	}
}

// Someone who gives up waiting for a command hasn't removed the rule.
func TestACancelledLook(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	e.fence.run = func(ctx context.Context, in string, args ...string) (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return e.nft.run(ctx, in, args...)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.guard(ctx); err != nil || e.apps["recipes"].app.Stale {
		t.Error(err, "the app has to start again")
	}
}

// The computer's firewall is started again, and then the owner's file is read.
func TestTheRuleWasAwayAndChanges(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.config("[[firewall.allow]]\napp = \"other\"\nto = \"192.0.2.10:631\"")
	if err := e.Reload(t.Context()); err != nil || e.docker.get("recipes").ID != first {
		t.Fatal("control: another app's exception started it again: ", err)
	}
	e.nft.text = ""
	e.config("")
	if err := e.Reload(t.Context()); err != nil || e.docker.get("recipes").ID == first {
		t.Error("the app goes on with what it opened while the rule was away: ", err)
	}
}

// Noting who must start again takes a while on a slow disk. The rule doesn't wait for
// it, and the next process knows all the same.
func TestTheRuleIsBackBeforeAnythingIsNoted(t *testing.T) {
	e := setup(t)
	e.live("recipes", 1)
	first := e.docker.get("recipes").ID
	e.nft.text = ""
	e.stop, e.building = func(error) {}, true
	before := e.nft.loads
	err := e.fence.keep(t.Context(), e.rule, func() {
		if e.nft.loads == before {
			t.Error("the rule is still away")
		}
		// The process ends here.
		e.restart(e.port)
		e.tend(t.Context())
	})
	if err != nil || e.docker.get("recipes").ID == first {
		t.Error("the app goes on with what it opened while the rule was away: ", err)
	}
}

// Images are removed one at a time, and builds get their turn between them.
func TestBuildsDontWaitForAllImages(t *testing.T) {
	e := setup(t)
	e.docker.images = []map[string]any{{"Id": "one"}, {"Id": "two"}}
	e.docker.slow = make(chan struct{})
	done := make(chan error)
	go func() { done <- e.sweepImages(t.Context()) }()
	var turn sync.WaitGroup
	e.docker.slow <- struct{}{} // the first list
	turn.Go(func() {
		e.builds.Lock()
		defer e.builds.Unlock()
		e.docker.mu.Lock()
		defer e.docker.mu.Unlock()
		if n := len(e.docker.removed); n != 1 {
			t.Error("its turn came after ", n)
		}
	})
	time.Sleep(20 * time.Millisecond) // it waits, and a mutex is fair to whoever waited for long
	e.docker.slow <- struct{}{}       // the first image
	turn.Wait()
	close(e.docker.slow)
	if err := <-done; err != nil || len(e.docker.removed) != 2 {
		t.Error(err, e.docker.removed)
	}
}
