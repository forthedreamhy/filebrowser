package fbhttp

import (
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
)

// Only explicitly selected fields reach the audit log. In particular, the URL,
// request body, headers, filesystem paths and handler errors can contain secrets.
type auditEvent struct {
	Type          string    `json:"type"`
	Time          time.Time `json:"time"`
	Event         string    `json:"event"`
	Method        string    `json:"method"`
	Status        int       `json:"status"`
	Result        string    `json:"result"`
	Peer          string    `json:"peer"`
	Actor         string    `json:"actor"`
	UserID        uint      `json:"user_id,omitempty"`
	Username      string    `json:"username,omitempty"`
	OwnerID       uint      `json:"owner_id,omitempty"`
	OwnerUsername string    `json:"owner_username,omitempty"`
	TargetUserID  uint      `json:"target_user_id,omitempty"`
	TeamID        uint      `json:"team_id,omitempty"`
	TargetTeamID  uint      `json:"target_team_id,omitempty"`
	Name          string    `json:"name,omitempty"`
}

type auditResponse struct {
	http.ResponseWriter
	status int
}

func (w *auditResponse) WriteHeader(status int) {
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

// Keep io.Copy's fast path to the underlying writer for large downloads.
func (w *auditResponse) ReadFrom(src io.Reader) (int64, error) {
	return io.Copy(w.ResponseWriter, src)
}

// The TCP peer may be a proxy. Forwarded headers are not authenticated.
func peerIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

func auditRequest(prefix string, r *http.Request, d *data, status int, failed bool) {
	if status == 0 {
		status = http.StatusOK
	}
	result := "success"
	switch {
	case status == http.StatusForbidden || status == http.StatusUnauthorized || status == http.StatusAccepted:
		// File Browser also uses 202 when the user lacks download permission.
		result = "denied"
	case failed || status >= 400:
		result = "failure"
	}

	event := auditAction(prefix, r, d, result != "success")
	if event == "" {
		return
	}

	entry := auditEvent{
		Type: "audit", Time: time.Now().UTC(), Event: event, Method: r.Method,
		Status: status, Result: result, Peer: peerIP(r.RemoteAddr),
		Actor: "anonymous", TargetUserID: d.auditTargetID,
		TeamID: d.teamID, TargetTeamID: d.auditTeamID,
	}
	if d.user != nil {
		if strings.HasPrefix(prefix, "/api/public/") {
			// Public handlers use the owner's filesystem, not their identity.
			entry.OwnerID, entry.OwnerUsername = d.user.ID, d.user.Username
		} else {
			entry.Actor, entry.UserID, entry.Username = "user", d.user.ID, d.user.Username
			if prefix == "/api/resources" || prefix == "/api/raw" || prefix == "/api/tus" ||
				(prefix == "/api/share" && r.Method == http.MethodPost) {
				name := path.Base(strings.ReplaceAll(r.URL.Path, "\\", "/"))
				if len(name) <= 255 && name != "/" && name != "." && name != ".." && !strings.ContainsAny(name, "\r\n?:") {
					entry.Name = name
				}
			}
		}
	}
	if prefix == "" && strings.HasPrefix(r.URL.Path, "/api/users/") {
		entry.TargetUserID, _ = getUserID(r)
	}
	if prefix == "" && strings.HasPrefix(r.URL.Path, "/api/teams/") {
		entry.TargetTeamID, _ = getUserID(r)
	}

	if event == "login" && status == http.StatusForbidden && entry.Peer != "" {
		// Keep the documented fail2ban filter working.
		log.Printf("/api/login: 403 %s", entry.Peer)
	}
	// Use the configured destination, without a second timestamp before the JSON.
	if line, err := json.Marshal(entry); err == nil {
		_, _ = log.Writer().Write(append(line, '\n'))
	}
}

func auditAction(prefix string, r *http.Request, d *data, failed bool) string {
	// These routes don't strip a prefix. Never log the request path itself.
	if prefix == "" {
		prefix = r.URL.Path
		if strings.HasPrefix(prefix, "/api/teams/") {
			if strings.HasSuffix(prefix, "/switch") {
				return "team.switch"
			}
			prefix = "/api/teams"
		}
		if strings.HasPrefix(prefix, "/api/users/") {
			if strings.HasSuffix(prefix, "/revoke") {
				return "session.revoke"
			}
			prefix = "/api/users"
		}
	}
	switch prefix {
	case "/api/login":
		return "login"
	case "/api/teams":
		switch r.Method {
		case http.MethodPost:
			return "team.create"
		case http.MethodPut:
			return "team.update"
		case http.MethodDelete:
			return "team.delete"
		}
	case "/api/logout":
		return "logout"
	case "/api/signup":
		return "signup"
	case "/api/renew":
		if failed {
			return "session.renew"
		}
	case "/api/public/share/":
		return "share.open"
	case "/api/public/dl/":
		return "share.download"
	case "/api/raw":
		return "file.download"
	case "/api/resources":
		switch r.Method {
		case http.MethodPost:
			if strings.HasSuffix(r.URL.Path, "/") {
				return "directory.create"
			}
			return "file.upload"
		case http.MethodPut:
			return "file.save"
		case http.MethodDelete:
			return "file.delete"
		case http.MethodPatch:
			switch r.URL.Query().Get("action") {
			case "copy":
				return "file.copy"
			case "rename":
				return "file.rename"
			}
		}
	case "/api/tus":
		switch r.Method {
		case http.MethodPost:
			if d.uploadComplete {
				return "upload.complete"
			}
			return "upload.start"
		case http.MethodDelete:
			return "upload.cancel"
		case http.MethodPatch:
			if failed {
				return "upload.chunk"
			}
			if d.uploadComplete {
				return "upload.complete"
			}
		}
	case "/api/share", "/api/shares":
		switch r.Method {
		case http.MethodPost:
			return "share.create"
		case http.MethodDelete:
			return "share.delete"
		default:
			return "share.list"
		}
	case "/api/users":
		switch r.Method {
		case http.MethodPost:
			return "user.create"
		case http.MethodPut:
			return "user.update"
		case http.MethodDelete:
			return "user.delete"
		}
	case "/api/settings":
		if r.Method == http.MethodPut {
			return "settings.update"
		}
	}
	// Routine reads, successful renewals and intermediate chunks are noisy.
	if failed {
		return "request.failed"
	}
	return ""
}
