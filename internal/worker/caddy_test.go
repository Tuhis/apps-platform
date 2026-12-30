package worker

import (
	"encoding/json"
	"testing"
)

func TestCaddyLimitsAnAppsHeaders(t *testing.T) {
	w := &Worker{cfg: &Config{Domain: "apps.example"}}
	b, err := json.Marshal(w.caddyConfig([]App{{Name: "one", Port: 20001, Current: 1}, {Name: "two", Port: 20002, Current: 3}}))
	if err != nil {
		t.Fatal(err)
	}
	var config any
	if err := json.Unmarshal(b, &config); err != nil {
		t.Fatal(err)
	}
	proxies := 0
	var look func(any)
	look = func(x any) {
		switch x := x.(type) {
		case []any:
			for _, y := range x {
				look(y)
			}
		case map[string]any:
			if x["handler"] == "reverse_proxy" {
				proxies++
				transport, _ := x["transport"].(map[string]any)
				if transport["protocol"] != "http" || transport["max_response_header_size"] != 16384.0 {
					t.Errorf("a proxy has the transport %v", transport)
				}
			}
			for _, y := range x {
				look(y)
			}
		}
	}
	look(config)
	if proxies != 2 {
		t.Errorf("%d proxies", proxies)
	}
}
