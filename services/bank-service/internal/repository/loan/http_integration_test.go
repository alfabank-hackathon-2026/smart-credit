package loanrepository_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	handler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/loan"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
)

func TestStrictHTTPDecisionsReplayRolesAndPagination(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	router := handler.New(f.u).Wrap(http.NotFoundHandler())
	actor := uuid.New()
	call := func(method, path, body, key, etag string, authorized bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if etag != "" {
			req.Header.Set("If-Match", etag)
		}
		if authorized {
			req = req.WithContext(auth.WithAnalystID(req.Context(), actor))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	base := "/backoffice/loans/" + f.loan.String()
	if r := call("GET", base, "", "", "", false); r.Code != 403 {
		t.Fatal(r.Code, r.Body)
	}
	if r := call("GET", base, "", "", "", true); r.Code != 200 || r.Header().Get("ETag") != "\"1\"" {
		t.Fatal(r.Code, r.Body)
	}
	id := f.request(t, "TRANCHE", 30000000)
	f.request(t, "TRANCHE", 20000000)
	r := call("GET", base+"/tranche-requests?limit=1", "", "", "", true)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var page struct {
		Next string `json:"next_cursor"`
	}
	if e := json.Unmarshal(r.Body.Bytes(), &page); e != nil || page.Next == "" {
		t.Fatal(r.Body, e)
	}
	if r = call("GET", base+"/tranche-requests?limit=1&cursor="+page.Next, "", "", "", true); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	path := base + "/tranche-requests/" + id.String() + "/decision"
	key := uuid.NewString()
	etag := fmt.Sprintf("\"%d\"", f.state(t).Loan.Version)
	if r = call("POST", path, `{"outcome":"APPROVE"}`, "", etag, true); r.Code != 400 {
		t.Fatal(r.Code, r.Body)
	}
	if r = call("POST", path, `{"outcome":"APPROVE"}`, key, "\"1\"", true); r.Code != 409 {
		t.Fatal(r.Code, r.Body)
	}
	r = call("POST", path, `{"outcome":"APPROVE"}`, key, etag, true)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	saved := append([]byte{}, r.Body.Bytes()...)
	savedTag := r.Header().Get("ETag")
	r = call("POST", path, `{"outcome":"APPROVE"}`, key, "\"1\"", true)
	if r.Code != 200 || !bytes.Equal(saved, r.Body.Bytes()) || r.Header().Get("ETag") != savedTag {
		t.Fatal(r.Code, r.Body)
	}
	if r = call("POST", path, `{"outcome":"REJECT","public_reason":"Отказ"}`, key, etag, true); r.Code != 409 {
		t.Fatal(r.Code, r.Body)
	}
	if r = call("POST", path, `{"outcome":"APPROVE"}`, key, etag, false); r.Code != 403 {
		t.Fatal("replay bypassed auth", r.Code)
	}
	if r = call("GET", base+"/tranche-requests?limit=1&cursor="+page.Next, "", "", "", true); r.Code != 409 {
		t.Fatal(r.Code, r.Body)
	}
	foreign := base + "/tranche-requests/" + uuid.NewString() + "/decision"
	if r = call("POST", foreign, `{"outcome":"APPROVE"}`, uuid.NewString(), savedTag, true); r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	if e := f.u.Tick(context.Background(), f.loan); e != nil {
		t.Fatal(e)
	}
}
