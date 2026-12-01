package gui_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"example.com/filedock/internal/gui"
)

func remoteRegisterAndLogin(t *testing.T, serverURL, username, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := http.Post(serverURL+"/api/v1/auth/register", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	resp, err = http.Post(serverURL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d", username, resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Token
}

func remoteUploadFile(t *testing.T, serverURL, token, name string, data []byte) string {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, serverURL+"/api/v1/files", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("remote upload = %d %s", resp.StatusCode, string(raw))
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.ID
}

func remoteReplaceFile(t *testing.T, serverURL, token, fileID string, data []byte) {
	t.Helper()
	headReq, _ := http.NewRequest(http.MethodHead, serverURL+"/api/v1/files/"+fileID+"/content", nil)
	headReq.Header.Set("Authorization", "Bearer "+token)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	etag := headResp.Header.Get("ETag")
	headResp.Body.Close()

	putReq, _ := http.NewRequest(http.MethodPut, serverURL+"/api/v1/files/"+fileID+"/content", bytes.NewReader(data))
	putReq.Header.Set("Authorization", "Bearer "+token)
	putReq.Header.Set("If-Match", etag)
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(putResp.Body)
		t.Fatalf("remote replace = %d %s", putResp.StatusCode, string(raw))
	}
}

func remoteDownloadFile(t *testing.T, serverURL, token, fileID string) []byte {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, serverURL+"/api/v1/files/"+fileID+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return data
}

func TestGUIManualSyncPullPushConflictAndDualSessionIsolation(t *testing.T) {
	remote := startRemoteServer(t)
	aliceToken := remoteRegisterAndLogin(t, remote.srv.URL, "alice", "password123")
	_ = remoteRegisterAndLogin(t, remote.srv.URL, "bob", "password123")

	fileID := remoteUploadFile(t, remote.srv.URL, aliceToken, "notes.txt", []byte("v1-initial"))

	// 1. Non-empty uninitialized --local-dir must refuse Pull and preserve existing files.
	nonEmptyDir := t.TempDir()
	keepPath := filepath.Join(nonEmptyDir, "existing.txt")
	if err := os.WriteFile(keepPath, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	gcNonEmpty := startGUIServer(t, remote.srv.URL, nonEmptyDir)
	gcNonEmpty.do(t, http.MethodPost, "/api/gui/auth/login", map[string]string{"username": "alice", "password": "password123"})
	r, raw := gcNonEmpty.do(t, http.MethodPost, "/api/gui/sync/pull", map[string]any{})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(raw), `"code":"dir_not_empty"`) {
		t.Fatalf("pull on non-empty dir = %d %s, want 409 dir_not_empty", r.StatusCode, string(raw))
	}
	if got, _ := os.ReadFile(keepPath); string(got) != "keep-me" {
		t.Fatalf("existing file was modified: %q", string(got))
	}

	// 2. Fresh empty --local-dir with ONE GUI server and TWO independent browser sessions (alice & bob).
	mirrorDir := t.TempDir()
	g, err := gui.NewServer(gui.Config{ServerURL: remote.srv.URL, LocalDir: mirrorDir})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(g.Handler())
	defer ts.Close()

	clientA, csrfA := newBrowserJarClient(t, ts.URL)
	clientB, csrfB := newBrowserJarClient(t, ts.URL)

	doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/auth/login", map[string]string{"username": "alice", "password": "password123"})
	doWithJar(t, clientB, csrfB, ts.URL, http.MethodPost, "/api/gui/auth/login", map[string]string{"username": "bob", "password": "password123"})

	// 2a. First Pull as alice succeeds (cursor 0 -> 1, downloaded 1).
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/pull", map[string]any{})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("first pull = %d %s", r.StatusCode, string(raw))
	}
	var pull1 struct {
		StartCursor   int64 `json:"start_cursor"`
		EndCursor     int64 `json:"end_cursor"`
		EventsApplied int   `json:"events_applied"`
		Downloaded    int   `json:"downloaded"`
	}
	_ = json.Unmarshal(raw, &pull1)
	if pull1.StartCursor != 0 || pull1.EndCursor != 1 || pull1.EventsApplied != 1 || pull1.Downloaded != 1 {
		t.Fatalf("first pull = %+v, want cursor 0->1 events=1 downloaded=1", pull1)
	}
	if got, _ := os.ReadFile(filepath.Join(mirrorDir, "notes.txt")); string(got) != "v1-initial" {
		t.Fatalf("pulled notes.txt = %q, want v1-initial", string(got))
	}

	// 2b. Repeated Pull as alice applies 0 events and keeps cursor=1.
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/pull", map[string]any{})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("second pull = %d %s", r.StatusCode, string(raw))
	}
	var pull2 struct {
		StartCursor   int64 `json:"start_cursor"`
		EndCursor     int64 `json:"end_cursor"`
		EventsApplied int   `json:"events_applied"`
	}
	_ = json.Unmarshal(raw, &pull2)
	if pull2.StartCursor != 1 || pull2.EndCursor != 1 || pull2.EventsApplied != 0 {
		t.Fatalf("second pull = %+v, want cursor 1->1 events=0", pull2)
	}

	// 2c. Bob (second browser session on SAME GUI instance) trying to Pull or Push mirrorDir bound to alice -> 409 user_mismatch!
	r, raw = doWithJar(t, clientB, csrfB, ts.URL, http.MethodPost, "/api/gui/sync/pull", map[string]any{})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(raw), `"code":"user_mismatch"`) {
		t.Fatalf("bob pull on alice mirror = %d %s, want 409 user_mismatch", r.StatusCode, string(raw))
	}
	r, raw = doWithJar(t, clientB, csrfB, ts.URL, http.MethodPost, "/api/gui/sync/push", map[string]string{"path": "notes.txt"})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(raw), `"code":"user_mismatch"`) {
		t.Fatalf("bob push on alice mirror = %d %s, want 409 user_mismatch", r.StatusCode, string(raw))
	}

	// 3. Push untracked local file -> rejected with 400 untracked_file.
	if err := os.WriteFile(filepath.Join(mirrorDir, "brand-new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/push", map[string]string{"path": "brand-new.txt"})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), `"code":"untracked_file"`) {
		t.Fatalf("push untracked file = %d %s, want 400 untracked_file", r.StatusCode, string(raw))
	}

	// 4. Push unchanged tracked file -> status "unchanged", cursor preserved.
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/push", map[string]string{"path": "notes.txt"})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"status":"unchanged"`) {
		t.Fatalf("push unchanged = %d %s, want 200 unchanged", r.StatusCode, string(raw))
	}

	// 5. Edit tracked file locally and Push -> rev 1->2, cursor remains 1!
	if err := os.WriteFile(filepath.Join(mirrorDir, "notes.txt"), []byte("v2-from-gui"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/push", map[string]string{"path": "notes.txt"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("push edited notes.txt = %d %s", r.StatusCode, string(raw))
	}
	var pushRes struct {
		Status      string `json:"status"`
		OldRevision int64  `json:"old_revision"`
		NewRevision int64  `json:"new_revision"`
		Cursor      int64  `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &pushRes)
	if pushRes.Status != "pushed" || pushRes.OldRevision != 1 || pushRes.NewRevision != 2 || pushRes.Cursor != 1 {
		t.Fatalf("pushRes = %+v, want pushed rev=1->2 cursor=1", pushRes)
	}
	if got := remoteDownloadFile(t, remote.srv.URL, aliceToken, fileID); string(got) != "v2-from-gui" {
		t.Fatalf("remote notes.txt after push = %q, want v2-from-gui", string(got))
	}

	// 6. Remote version competition: another client updates remote to v3 while GUI edits locally -> 412 conflict!
	//    Both local edits and remote v3 must be preserved!
	remoteReplaceFile(t, remote.srv.URL, aliceToken, fileID, []byte("v3-from-other-device"))
	if err := os.WriteFile(filepath.Join(mirrorDir, "notes.txt"), []byte("local-unsynced-edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, raw = doWithJar(t, clientA, csrfA, ts.URL, http.MethodPost, "/api/gui/sync/push", map[string]string{"path": "notes.txt"})
	if r.StatusCode != http.StatusPreconditionFailed || !strings.Contains(string(raw), `"code":"remote_version_conflict"`) {
		t.Fatalf("conflicting push = %d %s, want 412 remote_version_conflict", r.StatusCode, string(raw))
	}
	if gotLocal, _ := os.ReadFile(filepath.Join(mirrorDir, "notes.txt")); string(gotLocal) != "local-unsynced-edit" {
		t.Fatalf("local edit not preserved on conflict: %q", string(gotLocal))
	}
	if gotRemote := remoteDownloadFile(t, remote.srv.URL, aliceToken, fileID); string(gotRemote) != "v3-from-other-device" {
		t.Fatalf("remote v3 overwritten on conflict: %q", string(gotRemote))
	}
}
