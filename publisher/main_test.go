package main

import (
	"strings"
	"testing"
)

func TestAdminCommands(t *testing.T) {
	for args, want := range map[string]string{
		"admin list":          "GET /list",
		"admin stop todo":     "POST /stop/todo",
		"admin role a/b none": "POST /role/a%2Fb/none",
		"admin feedback":      "GET /feedback",
		"admin operator a on": "POST /operator/a/on",
		"admin operator a":    "",
		"admin alarms":        "GET /alarms",
		"admin alarm-ack 7":   "POST /alarm-ack/7",
		"admin alarm-test":    "POST /alarm-test",

		"admin secrets-adopt":                   "POST /secrets-adopt",
		"admin secrets-rekey":                   "POST /secrets-rekey",
		"admin secrets-retire 0123456789abcdef": "POST /secrets-retire/0123456789abcdef",
		"admin secrets-retire":                  "",
		"admin secrets-rekey todo":              "",

		"admin limits todo":                              "POST /limits?app=todo",
		"admin limits todo memory=1024 data=5120":        "POST /limits?app=todo&set=memory%3D1024&set=data%3D5120",
		"admin limits todo default":                      "POST /limits?app=todo&set=default",
		"admin limits --user anna":                       "POST /limits?user=anna",
		"admin limits --user anna memory=4096 disk=9000": "POST /limits?set=memory%3D4096&set=disk%3D9000&user=anna",
		"admin limits a&user=b x#y":                      "POST /limits?app=a%26user%3Db&set=x%23y",   // refused by the publisher
		"admin limits todo --user anna":                  "POST /limits?app=todo&set=--user&set=anna", // so is this

		"admin access todo":                   "GET /access/todo",
		"admin access todo everyone":          "POST /access/todo/everyone",
		"admin access todo add a/b":           "POST /access/todo/add/a%2Fb",
		"admin access-compare":                "GET /access-compare",
		"admin access-compare give todo":      "POST /access-compare/give/todo",
		"admin access-compare drop todo anna": "POST /access-compare/drop/todo/anna",
		"admin access-ask-all":                "GET /access-ask-all",
		"admin access-close-all":              "POST /access-close-all",

		"admin creator-links":          "GET /creator-links",
		"admin creator-link-end 7":     "POST /creator-link-end/7",
		"admin creator-link-end":       "",
		"admin creator-invites":        "GET /creator-invites",
		"admin creator-invites anna 3": "POST /creator-invites/anna/3",
		"admin creator-invites anna":   "",

		"admin computers":          "GET /computers",
		"admin computers anna 2":   "POST /computers/anna/2",
		"admin computers anna":     "",
		"admin computer-cut-off 7": "POST /computer-cut-off/7",
		"admin computer-cut-off":   "",

		"admin access":              "",
		"admin access-compare give": "",
		"admin access todo add a b": "",
		"admin limits":              "",
		"admin limits --user":       "",
		"limits todo":               "",
		"admin limit todo":          "",
		"admin":                     "",
		"admin stop":                "",
		"admin stop todo memory=1":  "",
		"admin list limits todo":    "",
		"admin role somebody":       "",
		"admin access-init limits ": "",
	} {
		method, path := command(strings.Split(args, " "))
		if got := method + " " + path; got != want && (want != "" || path != "") {
			t.Errorf("%s: %s, not %s", args, got, want)
		}
	}
	// A name can have a space.
	if _, path := command([]string{"admin", "limits", "--user", "anna b", "default"}); path != "/limits?set=default&user=anna+b" {
		t.Error(path)
	}
	// What makes no sense is never sent.
	if err := admin([]string{"admin", "limits", "--user"}); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
		t.Error(err)
	}
}
