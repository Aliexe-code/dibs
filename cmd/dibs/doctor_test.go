// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Aliexe-code/dibs/internal/doctor"
	"github.com/Aliexe-code/dibs/internal/github"
)

// useDoctorFake serves /user and /rate_limit. With reject, /user answers 401
// and echoes the Authorization header inside the JSON message.
func useDoctorFake(t *testing.T, token string, reject bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			if reject {
				msg, _ := json.Marshal(map[string]string{"message": "Bad credentials: " + r.Header.Get("Authorization")})
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write(msg)
				return
			}
			w.Header().Set("X-OAuth-Scopes", "repo")
			fmt.Fprint(w, `{"login":"octocat"}`)
		case "/rate_limit":
			if reject { // real GitHub rejects a bad token on every endpoint
				msg, _ := json.Marshal(map[string]string{"message": "Bad credentials: " + r.Header.Get("Authorization")})
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write(msg)
				return
			}
			fmt.Fprint(w, `{"resources":{"core":{"limit":5000,"remaining":4000,"reset":4102444800},"search":{"limit":30,"remaining":30,"reset":4102444800},"graphql":{"limit":5000,"remaining":5000,"reset":4102444800}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldNew, oldTerm := doctorNewClient, doctorIsTerminal
	t.Cleanup(func() { doctorNewClient, doctorIsTerminal = oldNew, oldTerm })
	doctorNewClient = func() (*github.Client, string) {
		c := github.New(token)
		c.BaseURL = srv.URL
		return c, "$GITHUB_TOKEN"
	}
	doctorIsTerminal = func(io.Writer) bool { return true }
}

func TestDoctorHealthy(t *testing.T) {
	useDoctorFake(t, "tok", false)
	var out, errb bytes.Buffer
	if err := runDoctor(context.Background(), nil, &out, &errb); err != nil {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "ok    token") {
		t.Errorf("output = %s", out.String())
	}
}

func TestDoctorRejectedToken(t *testing.T) {
	useDoctorFake(t, "tok", true)
	var out, errb bytes.Buffer
	err := runDoctor(context.Background(), nil, &out, &errb)
	if !errors.Is(err, errReported) {
		t.Fatalf("err = %v, want errReported", err)
	}
	if !strings.Contains(out.String(), "fail  token") {
		t.Errorf("output = %s", out.String())
	}
}

func TestDoctorJSON(t *testing.T) {
	useDoctorFake(t, "tok", false)
	var out, errb bytes.Buffer
	if err := runDoctor(context.Background(), []string{"--json"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	var rep doctor.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out.String())
	}
	if len(rep.Checks) != 8 || rep.Checks[0].Name != "token" {
		t.Errorf("checks = %+v", rep.Checks)
	}
}

func TestDoctorPositionalArg(t *testing.T) {
	var out, errb bytes.Buffer
	err := runDoctor(context.Background(), []string{"extra"}, &out, &errb)
	if !errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want errUsage", err)
	}
	if !strings.Contains(errb.String(), "Usage: dibs doctor") {
		t.Errorf("stderr = %s", errb.String())
	}
}

func TestDoctorNeverLeaksToken(t *testing.T) {
	const secret = "ghp_SECRETdoctor123"
	for _, reject := range []bool{false, true} {
		for _, args := range [][]string{nil, {"--json"}} {
			useDoctorFake(t, secret, reject)
			var out, errb bytes.Buffer
			_ = runDoctor(context.Background(), args, &out, &errb)
			all := out.String() + errb.String()
			for _, s := range []string{secret, "ghp_SECR"} {
				if strings.Contains(all, s) {
					t.Errorf("reject=%v args=%v leaked %q:\n%s", reject, args, s, all)
				}
			}
			if reject && !strings.Contains(all, "HTTP 401: bad credentials") {
				t.Errorf("want fixed 401 text, got:\n%s", all)
			}
		}
	}
}
