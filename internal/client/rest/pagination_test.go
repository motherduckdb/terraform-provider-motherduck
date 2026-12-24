package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientPaginationCursorPrecedence(t *testing.T) {
	cases := []struct {
		name   string
		fields string
		cursor string
	}{
		{"absent", ``, ""},
		{"null", `,"next_cursor":null,"next_page_token":null,"pagination":null`, ""},
		{"empty", `,"next_cursor":"","next_page_token":"","pagination":{"next_cursor":"","next_page_token":"","cursor":""}`, ""},
		{"top cursor wins", `,"next_cursor":"top-cursor","next_page_token":"top-token","pagination":{"next_cursor":"nested-cursor","next_page_token":"nested-token","cursor":"nested-fallback"}`, "top-cursor"},
		{"top token wins", `,"next_cursor":"","next_page_token":"top-token","pagination":{"next_cursor":"nested-cursor","next_page_token":"nested-token","cursor":"nested-fallback"}`, "top-token"},
		{"nested cursor wins", `,"next_cursor":null,"pagination":{"next_cursor":"nested-cursor","next_page_token":"nested-token","cursor":"nested-fallback"}`, "nested-cursor"},
		{"nested token wins", `,"pagination":{"next_cursor":"","next_page_token":"nested-token","cursor":"nested-fallback"}`, "nested-token"},
		{"nested fallback", `,"pagination":{"next_cursor":null,"next_page_token":"","cursor":"nested-fallback"}`, "nested-fallback"},
		{"opaque cursor", `,"next_cursor":"page+2/%& ?=é"`, "page+2/%& ?=é"},
		{"whitespace cursor skipped", `,"next_cursor":" \t","next_page_token":"top-token"`, "top-token"},
		{"padded cursor preserved", `,"next_cursor":" page-2 "`, " page-2 "},
	}
	endpoints := []struct {
		name    string
		path    string
		items   string
		readIDs func(*Client) ([]string, error)
	}{
		{
			name: "tokens", path: "/v1/users/svc/tokens", items: `"tokens":[{"id":%q}]`,
			readIDs: func(client *Client) ([]string, error) {
				tokens, err := client.ListTokens(t.Context(), "svc")
				var ids []string
				for _, token := range tokens {
					ids = append(ids, token.ID)
				}
				return ids, err
			},
		},
		{
			name: "accounts", path: "/v1/active_accounts", items: `"accounts":[{"username":%q}]`,
			readIDs: func(client *Client) ([]string, error) {
				accounts, err := client.ActiveAccounts(t.Context())
				if err != nil {
					return nil, err
				}
				var ids []string
				for _, account := range accounts.Accounts {
					ids = append(ids, account.Username)
				}
				return ids, nil
			},
		},
	}
	for _, endpoint := range endpoints {
		for _, tc := range cases {
			t.Run(endpoint.name+"/"+tc.name, func(t *testing.T) {
				requests := make(chan string, 4)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests <- r.URL.RequestURI()
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.Method != http.MethodGet || r.URL.Path != endpoint.path:
						http.Error(w, "unexpected endpoint", http.StatusBadRequest)
					case r.URL.RawQuery == "":
						_, _ = fmt.Fprintf(w, "{%s%s}", fmt.Sprintf(endpoint.items, "first"), tc.fields)
					case tc.cursor != "" && r.URL.RawQuery == "page_token="+url.QueryEscape(tc.cursor):
						_, _ = fmt.Fprintf(w, "{%s}", fmt.Sprintf(endpoint.items, "second"))
					default:
						http.Error(w, "unexpected cursor", http.StatusBadRequest)
					}
				}))
				defer server.Close()
				client, err := New(server.URL, "admin-token")
				if err != nil {
					t.Fatal(err)
				}
				ids, err := endpoint.readIDs(client)
				if err != nil {
					t.Fatal(err)
				}
				wantIDs := []string{"first"}
				wantRequests := []string{endpoint.path}
				if tc.cursor != "" {
					wantIDs = append(wantIDs, "second")
					wantRequests = append(wantRequests, endpoint.path+"?page_token="+url.QueryEscape(tc.cursor))
				}
				if !reflect.DeepEqual(ids, wantIDs) {
					t.Fatalf("items = %v, want %v", ids, wantIDs)
				}
				var gotRequests []string
				for len(requests) > 0 {
					gotRequests = append(gotRequests, <-requests)
				}
				if !reflect.DeepEqual(gotRequests, wantRequests) {
					t.Fatalf("requests = %v, want %v", gotRequests, wantRequests)
				}
			})
		}
	}
}

func TestClientListUsersWalksPageTokensAndDropsRepeats(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet || r.URL.Path != "/v1/users" {
			http.Error(w, "unexpected endpoint", http.StatusBadRequest)
			return
		}
		switch r.URL.Query().Get("page_token") {
		case "":
			_, _ = fmt.Fprint(w, `{"users":[{"id":"u1","username":"alice","roles":["admin"]},{"id":"u2","username":"bob","roles":[]}],"total_count":3,"next_page_token":"tok-2"}`)
		case "tok-2":
			// A user inserted mid-walk shifts bob onto the second page as well.
			_, _ = fmt.Fprint(w, `{"users":[{"id":"u2","username":"bob","roles":[]},{"id":"u3","username":"svc","is_service_account":true,"roles":[]}],"total_count":4,"next_page_token":null}`)
		default:
			http.Error(w, "unexpected page token", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "admin-token")
	if err != nil {
		t.Fatal(err)
	}
	isDeprovisioned := false
	users, err := client.ListUsers(t.Context(), ListUsersFilter{IsDeprovisioned: &isDeprovisioned})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, user := range users {
		ids = append(ids, user.ID)
	}
	if want := []string{"u1", "u2", "u3"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("user ids = %v, want %v", ids, want)
	}
	if !users[2].IsServiceAccount || !reflect.DeepEqual(users[0].Roles, []string{"admin"}) {
		t.Fatalf("users = %#v, want decoded service account flag and roles", users)
	}
	wantRequests := []string{
		"/v1/users?is_deprovisioned=false&limit=1000",
		"/v1/users?is_deprovisioned=false&limit=1000&page_token=tok-2",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

// TestCollectPagesEmptyListingEncodesAsEmptyArray keeps an empty listing from
// encoding as JSON null in data source outputs such as accounts_json.
func TestCollectPagesEmptyListingEncodesAsEmptyArray(t *testing.T) {
	for name, body := range map[string]string{
		"missing items": `{}`,
		"null items":    `{"accounts":null}`,
		"empty items":   `{"accounts":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			client, err := New(server.URL, "admin-token")
			if err != nil {
				t.Fatal(err)
			}
			accounts, err := client.ActiveAccounts(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(accounts.Accounts)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != "[]" {
				t.Fatalf("empty listing encodes as %s, want []", encoded)
			}
		})
	}
}

func TestClientListUsersRecentReusesAListingUntilAWrite(t *testing.T) {
	var listings atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			listings.Add(1)
			_, _ = fmt.Fprint(w, `{"users":[{"id":"1","username":"svc","is_service_account":true}]}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "admin")
	if err != nil {
		t.Fatal(err)
	}
	serviceAccounts := true
	filter := ListUsersFilter{IsServiceAccount: &serviceAccounts}

	for i, wantCached := range []bool{false, true, true} {
		users, cached, err := client.ListUsersRecent(t.Context(), filter, time.Minute)
		if err != nil || len(users) != 1 || cached != wantCached {
			t.Fatalf("read %d = %v, cached %t, %v, want one user and cached %t", i, users, cached, err, wantCached)
		}
	}
	if _, cached, err := client.ListUsersRecent(t.Context(), ListUsersFilter{}, time.Minute); err != nil || cached {
		t.Fatalf("another filter must fetch its own listing, cached %t, %v", cached, err)
	}
	if _, cached, err := client.ListUsersRecent(t.Context(), filter, -1); err != nil || cached {
		t.Fatalf("an expired listing must be fetched again, cached %t, %v", cached, err)
	}
	if err := client.DeleteUser(t.Context(), "svc"); err != nil {
		t.Fatal(err)
	}
	if _, cached, err := client.ListUsersRecent(t.Context(), filter, time.Minute); err != nil || cached {
		t.Fatalf("a listing must be fetched again after a delete, cached %t, %v", cached, err)
	}
	if got := listings.Load(); got != 4 {
		t.Fatalf("listings fetched = %d, want 4", got)
	}
}

func TestClientListUsersRecentHonorsCanceledWaiter(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = fmt.Fprint(w, `{"users":[{"id":"1","username":"svc","is_service_account":true}]}`)
	}))
	defer server.Close()
	client, err := New(server.URL, "admin")
	if err != nil {
		t.Fatal(err)
	}
	filter := ListUsersFilter{}
	firstDone := make(chan error, 1)
	go func() {
		_, _, err := client.ListUsersRecent(context.Background(), filter, time.Minute)
		firstDone <- err
	}()
	<-started

	waiterCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	waiterDone := make(chan error, 1)
	go func() {
		_, _, err := client.ListUsersRecent(waiterCtx, filter, time.Minute)
		waiterDone <- err
	}()
	var waiterErr error
	select {
	case waiterErr = <-waiterDone:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatalf("canceled waiter remained blocked behind the network request, first request returned %v", <-firstDone)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("initial listing error = %v", err)
	}
	if !errors.Is(waiterErr, context.DeadlineExceeded) {
		t.Fatalf("waiter error = %v, want context deadline exceeded", waiterErr)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("listing requests = %d, want one shared request", got)
	}
}

func TestClientListUsersRecentDiscardsListingInvalidatedByWrite(t *testing.T) {
	var requests atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	deleteSeen := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if requests.Add(1) == 1 {
				close(firstStarted)
				<-releaseFirst
				_, _ = fmt.Fprint(w, `{"users":[{"id":"old","username":"svc","is_service_account":true}]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"users":[{"id":"new","username":"svc","is_service_account":true}]}`)
		case http.MethodDelete:
			close(deleteSeen)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "admin")
	if err != nil {
		t.Fatal(err)
	}
	firstDone := make(chan []User, 1)
	firstErr := make(chan error, 1)
	go func() {
		users, _, err := client.ListUsersRecent(context.Background(), ListUsersFilter{}, time.Minute)
		firstDone <- users
		firstErr <- err
	}()
	<-firstStarted
	deleteDone := make(chan error, 1)
	go func() { deleteDone <- client.DeleteUser(context.Background(), "svc") }()
	<-deleteSeen
	var deleteErr error
	select {
	case deleteErr = <-deleteDone:
	case <-time.After(2 * time.Second):
		close(releaseFirst)
		<-firstDone
		t.Fatal("delete remained blocked behind the in-flight listing")
	}
	close(releaseFirst)
	if deleteErr != nil {
		t.Fatalf("delete error = %v", deleteErr)
	}
	if err := <-firstErr; err != nil {
		t.Fatalf("listing error = %v", err)
	}
	users := <-firstDone
	if len(users) != 1 || users[0].ID != "new" {
		t.Fatalf("listing = %#v, want the post-write listing", users)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("listing requests = %d, want two requests after invalidation", got)
	}
}

// Refresh treats absence from the listing as deletion, so a response without
// the users array must not read as an empty organization.
func TestClientListUsersRejectsMissingArray(t *testing.T) {
	for _, body := range []string{`{}`, `{"users":null}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, body)
		}))
		client, err := New(server.URL, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if users, err := client.ListUsers(t.Context(), ListUsersFilter{}); err == nil {
			t.Fatalf("ListUsers with body %s = %v, want an error", body, users)
		}
		server.Close()
	}
}
