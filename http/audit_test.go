package fbhttp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

func captureAudit(t *testing.T) *bytes.Buffer {
	t.Helper()
	old := log.Writer()
	t.Cleanup(func() { log.SetOutput(old) })
	buf := new(bytes.Buffer)
	log.SetOutput(buf)
	return buf
}

func readAudit(t *testing.T, buf *bytes.Buffer, private string) auditEvent {
	t.Helper()
	line, err := buf.ReadBytes('\n')
	if err != nil || bytes.Contains(line, []byte(private)) {
		t.Fatal("audit line missing or contained private data")
	}
	var event auditEvent
	if json.Unmarshal(line, &event) != nil || event.Type != "audit" || event.Time.IsZero() {
		t.Fatal("expected one JSON audit event with timestamp")
	}
	return event
}

func TestAuditLoginFailure(t *testing.T) {
	private := rand.Text()
	st := scopedUserStorage(t, t.TempDir(), users.Permissions{}, []byte(rand.Text()))
	buf := captureAudit(t)
	handler := handle(func(http.ResponseWriter, *http.Request, *data) (int, error) {
		return http.StatusForbidden, errors.New(private)
	}, "", st, &settings.Server{})

	req := httptest.NewRequest(http.MethodPost, "/api/login?next="+private, strings.NewReader(private))
	req.RemoteAddr = "192.0.2.9:1234"
	req.Header.Set("X-Forwarded-For", "192.0.2.20")
	req.Header.Set("X-Auth", private)
	req.AddCookie(&http.Cookie{Name: "auth", Value: private})
	handler.ServeHTTP(httptest.NewRecorder(), req)

	legacy, err := buf.ReadString('\n')
	if err != nil || !strings.HasSuffix(legacy, "/api/login: 403 192.0.2.9\n") || strings.Contains(legacy, private) {
		t.Fatal("expected a minimal fail2ban line with the TCP peer")
	}
	event := readAudit(t, buf, private)
	if event.Event != "login" || event.Actor != "anonymous" || event.Method != "POST" ||
		event.Status != 403 || event.Peer != "192.0.2.9" || event.Result != "denied" || buf.Len() != 0 {
		t.Fatal("expected one denied login event")
	}
}

func TestAuditRedisConfigError(t *testing.T) {
	private := rand.Text()
	// A malformed escape makes URL parsing fail before any network access.
	_, err := newRedisUploadCache("redis://user:" + private + "@localhost/%zz")
	if err == nil || strings.Contains(err.Error(), private) {
		t.Fatal("invalid Redis configuration should fail without exposing credentials")
	}
}

func TestAuditDownloadStatus(t *testing.T) {
	private := rand.Text()
	st := scopedUserStorage(t, t.TempDir(), users.Permissions{}, []byte(rand.Text()))
	buf := captureAudit(t)
	handler := handle(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		d.user = &users.User{ID: 2, Username: "user", Scope: private}
		d.tokenID, d.sessionID = private, private
		http.ServeContent(w, r, "file.txt", time.Time{}, strings.NewReader("hello"))
		return 0, nil
	}, "/api/raw", st, &settings.Server{})

	for _, tc := range []struct {
		header string
		status int
		result string
	}{
		{"bytes=1-2", 206, "success"},
		{"bytes=20-30", 416, "failure"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/raw/"+private+"/file.txt?key="+private, http.NoBody)
		req.Header.Set("Range", tc.header)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		event := readAudit(t, buf, private)
		if rec.Code != tc.status || event.Status != tc.status || event.Result != tc.result ||
			event.Event != "file.download" || event.Name != "file.txt" ||
			event.UserID != 2 || event.Username != "user" || event.Actor != "user" {
			t.Fatalf("incorrect download status or identity for %s", tc.header)
		}
		if tc.status == 206 && rec.Body.String() != "el" {
			t.Error("partial download content changed")
		}
	}
}

func TestAuditShareAndAccountIdentity(t *testing.T) {
	buf := captureAudit(t)
	private := rand.Text()
	d := &data{user: &users.User{ID: 3, Username: "owner"}}
	for _, prefix := range []string{"/api/public/dl/", "/api/public/share/"} {
		req := httptest.NewRequest(http.MethodGet, "/"+private+"?token="+private, http.NoBody)
		req.RemoteAddr = "[2001:db8::1]:1234"
		auditRequest(prefix, req, d, 0, false)
		event := readAudit(t, buf, private)
		if event.Actor != "anonymous" || event.UserID != 0 || event.Username != "" ||
			event.OwnerID != 3 || event.OwnerUsername != "owner" || event.Name != "" ||
			event.Peer != "2001:db8::1" || event.Status != 200 {
			t.Error("public visitor was not distinguished from the share owner")
		}
	}

	req := httptest.NewRequest(http.MethodDelete, "/"+private, http.NoBody)
	auditRequest("/api/share", req, d, 200, false)
	if event := readAudit(t, buf, private); event.Event != "share.delete" || event.Name != "" {
		t.Error("share removal must omit the identifier")
	}

	req = httptest.NewRequest(http.MethodPost, "/api/users/7/revoke", http.NoBody)
	auditRequest("", mux.SetURLVars(req, map[string]string{"id": "7"}), d, 204, false)
	if event := readAudit(t, buf, private); event.Event != "session.revoke" || event.UserID != 3 || event.TargetUserID != 7 {
		t.Error("administrator and target account must be distinguishable")
	}
}

func TestAuditMutationsAndRenewals(t *testing.T) {
	buf := captureAudit(t)
	private := rand.Text()
	for _, tc := range []struct {
		method, prefix, path string
		status               int
		event                string
	}{
		{"POST", "", "/api/login", 200, "login"},
		{"POST", "", "/api/logout", 204, "logout"},
		{"POST", "", "/api/renew", 401, "session.renew"},
		{"POST", "", "/api/renew", 200, ""},
		{"PUT", "", "/api/settings", 200, "settings.update"},
		{"PUT", "", "/api/users/2", 403, "user.update"},
		{"DELETE", "/api/tus", "/report", 204, "upload.cancel"},
		{"POST", "/api/share", "/report", 200, "share.create"},
		{"POST", "/api/resources", "/report", 200, "file.upload"},
		{"POST", "/api/resources", "/folder/", 200, "directory.create"},
		{"PUT", "/api/resources", "/report", 200, "file.save"},
		{"PATCH", "/api/resources", "/report?action=copy&destination=" + private, 200, "file.copy"},
		{"PATCH", "/api/resources", "/report?action=rename&destination=" + private, 200, "file.rename"},
		{"DELETE", "/api/resources", "/report", 204, "file.delete"},
		{"GET", "/api/raw", "/report", 202, "file.download"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, http.NoBody)
		auditRequest(tc.prefix, req, &data{user: &users.User{ID: 1}}, tc.status, false)
		if tc.event == "" {
			if buf.Len() != 0 {
				t.Fatal("successful renewal should be silent")
			}
			continue
		}
		event := readAudit(t, buf, private)
		if event.Event != tc.event || (tc.status == http.StatusAccepted && event.Result != "denied") {
			t.Errorf("incorrect audit classification for %s", tc.event)
		}
	}
}

func TestAuditTusEmptyFile(t *testing.T) {
	f := newTusTestFixture(t)
	buf := captureAudit(t)
	f.create(t, "empty.txt", 0)
	f.srv.Close()
	event := readAudit(t, buf, f.token)
	if event.Event != "upload.complete" || event.Status != http.StatusCreated || buf.Len() != 0 {
		t.Error("empty upload should complete in the creation request")
	}
}

func TestAuditTusChunkVolume(t *testing.T) {
	f := newTusTestFixture(t)
	buf := captureAudit(t)
	url := f.create(t, "report.txt", 4)
	for _, offset := range []int{0, 0, 2} {
		res, _ := f.patch(t, url, offset, []byte("hi"))
		res.Body.Close()
	}
	f.srv.Close()
	for _, want := range []struct {
		event  string
		status int
	}{
		{"upload.start", 201},
		{"upload.chunk", 409},
		{"upload.complete", 204},
	} {
		event := readAudit(t, buf, f.token)
		if event.Event != want.event || event.Status != want.status || event.Name != "report.txt" {
			t.Fatalf("expected %s status %d", want.event, want.status)
		}
	}
	if buf.Len() != 0 {
		t.Error("successful intermediate chunks should not result in audit lines")
	}
}
