package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunFlags(t *testing.T) {
	for _, args := range [][]string{{"-nope"}, {"-mix", "dance=1"}, {"-users", "0"}, {"-rate", "-1"}, {"-report", "school"}} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), args, &out, &errOut); code != 2 {
			t.Errorf("%v: exit %d (%s)", args, code, errOut.String())
		}
	}
}

// Against a stand-in app that answers everything: the table lists every action.
func TestRunTable(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.SetCookie(w, &http.Cookie{Name: "s", Value: "1"})
			http.Redirect(w, r, map[string]string{"/login": "/", "/attendance/checkin": "/attendance"}[r.URL.Path], http.StatusSeeOther)
			return
		}
		w.Write([]byte(`<input name="course" value="1">`))
	}))
	defer ts.Close()
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"-url", ts.URL, "-duration", "300ms", "-users", "2", "-every", "100ms"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, want := range []string{"# loadgen →", "req/s", "action", "login", "search", "attendance", "report", "p95"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestRunAppDown(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL
	ts.Close()
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"-url", url, "-duration", "200ms", "-every", "0", "-rate", "20"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "every request failed") {
		t.Errorf("exit %d, %s", code, errOut.String())
	}
}
