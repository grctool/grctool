// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestServer(handler http.HandlerFunc) (*httptest.Server, *HTTPClient) {
	server := httptest.NewServer(handler)
	client := NewHTTPClient(HTTPClientConfig{
		BaseURL: server.URL,
		APIKey:  "test-api-key",
		Timeout: 5 * time.Second,
		Retry:   httpretry.Policy{BaseDelay: time.Millisecond},
	})
	return server, client
}

func TestHTTPClient_TestConnection_Success(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-api-key", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		w.WriteHeader(http.StatusOK)
		assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{Data: json.RawMessage("[]")}))
	})
	defer server.Close()

	err := client.TestConnection(context.Background())
	assert.NoError(t, err)
}

func TestHTTPClient_TestConnection_Unauthorized(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	defer server.Close()

	err := client.TestConnection(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}

func TestHTTPClient_TestConnection_Forbidden(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	defer server.Close()

	err := client.TestConnection(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "403")
}

func TestHTTPClient_ListPolicies(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/policies", r.URL.Path)
		assert.Equal(t, "1", r.URL.Query().Get("page")) // 0-indexed input → 1-indexed API
		assert.Equal(t, "25", r.URL.Query().Get("per_page"))
		assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
			Data: json.RawMessage(`[{"id":"p1","title":"Policy One","version":2},{"id":"p2","title":"Policy Two","version":1}]`),
			Meta: &apiMeta{Page: 1, PerPage: 25, Total: 42},
		}))
	})
	defer server.Close()

	policies, total, err := client.ListPolicies(context.Background(), 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 42, total)
	assert.Len(t, policies, 2)
	assert.Equal(t, "p1", policies[0].ID)
	assert.Equal(t, "Policy One", policies[0].Title)
}

func TestHTTPClient_ListPolicies_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, writeErr := w.Write([]byte("internal error"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	_, _, err := client.ListPolicies(context.Background(), 0, 25)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "500")
}

func TestHTTPClient_GetPolicy(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/policies/p1", r.URL.Path)
		// Return without envelope (raw body)
		assert.NoError(t, json.NewEncoder(w).Encode(AHQPolicy{ID: "p1", Title: "Test Policy", Content: "# Test", Version: 5}))
	})
	defer server.Close()

	policy, err := client.GetPolicy(context.Background(), "p1")
	require.NoError(t, err)
	assert.Equal(t, "p1", policy.ID)
	assert.Equal(t, "Test Policy", policy.Title)
	assert.Equal(t, 5, policy.Version)
}

func TestHTTPClient_GetPolicy_NotFound(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	defer server.Close()

	_, err := client.GetPolicy(context.Background(), "nonexistent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

func TestHTTPClient_CreatePolicy(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/api/v1/policies", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var received AHQPolicy
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&received))
		assert.Equal(t, "New Policy", received.Title)

		w.WriteHeader(http.StatusCreated)
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
			"data": map[string]string{"id": "p-new-1"},
		}))
	})
	defer server.Close()

	id, err := client.CreatePolicy(context.Background(), &AHQPolicy{Title: "New Policy", Content: "# New"})
	require.NoError(t, err)
	assert.Equal(t, "p-new-1", id)
}

func TestHTTPClient_CreatePolicy_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, writeErr := w.Write([]byte("validation failed"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	_, err := client.CreatePolicy(context.Background(), &AHQPolicy{Title: "Bad"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "422")
}

func TestHTTPClient_UpdatePolicy(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "PUT", r.Method)
		assert.Equal(t, "/api/v1/policies/p1", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	})
	defer server.Close()

	err := client.UpdatePolicy(context.Background(), "p1", &AHQPolicy{Title: "Updated"})
	assert.NoError(t, err)
}

func TestHTTPClient_UpdatePolicy_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, writeErr := w.Write([]byte("forbidden"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.UpdatePolicy(context.Background(), "p1", &AHQPolicy{Title: "Fail"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "403")
}

func TestHTTPClient_DeletePolicy(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "DELETE", r.Method)
		assert.Equal(t, "/api/v1/policies/p1", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})
	defer server.Close()

	err := client.DeletePolicy(context.Background(), "p1")
	assert.NoError(t, err)
}

func TestHTTPClient_DeletePolicy_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, writeErr := w.Write([]byte("not found"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.DeletePolicy(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestHTTPClient_ListPolicies_NoEnvelope(t *testing.T) {
	t.Parallel()
	// Some APIs return a flat array without the data/meta envelope.
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewEncoder(w).Encode([]AHQPolicy{
			{ID: "p1", Title: "Flat Response"},
		}))
	})
	defer server.Close()

	policies, total, err := client.ListPolicies(context.Background(), 0, 25)
	require.NoError(t, err)
	assert.Equal(t, 0, total) // no total was given
	assert.Len(t, policies, 1)
}

func TestHTTPClient_CompileTimeInterface(t *testing.T) {
	var _ AccountableHQClient = (*HTTPClient)(nil)
}

func TestHTTPClient_ControlsCRUD(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	var createdBody, updatedBody []byte
	var deletedID string

	mux.HandleFunc("/api/v1/controls", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.Equal(t, "1", r.URL.Query().Get("page"))
			assert.Equal(t, "25", r.URL.Query().Get("per_page"))
			assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
				Data: json.RawMessage(`[{"id":"c1","name":"Control One"},{"id":"c2","name":"Control Two"}]`),
				Meta: &apiMeta{Page: 1, PerPage: 25, Total: 2},
			}))
		case "POST":
			createdBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]string{"id": "c-new-1"},
			}))
		}
	})

	mux.HandleFunc("/api/v1/controls/c1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.NoError(t, json.NewEncoder(w).Encode(AHQControl{ID: "c1", Name: "Control One", Status: "implemented"}))
		case "PUT":
			updatedBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		case "DELETE":
			deletedID = "c1"
			w.WriteHeader(http.StatusNoContent)
		}
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL, APIKey: "test-api-key"})

	controls, total, err := client.ListControls(context.Background(), 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, controls, 2)
	assert.Equal(t, "c1", controls[0].ID)

	control, err := client.GetControl(context.Background(), "c1")
	require.NoError(t, err)
	assert.Equal(t, "Control One", control.Name)

	id, err := client.CreateControl(context.Background(), &AHQControl{Name: "New Control"})
	require.NoError(t, err)
	assert.Equal(t, "c-new-1", id)
	assert.Contains(t, string(createdBody), "New Control")

	err = client.UpdateControl(context.Background(), "c1", &AHQControl{Name: "Updated Control"})
	require.NoError(t, err)
	assert.Contains(t, string(updatedBody), "Updated Control")

	err = client.DeleteControl(context.Background(), "c1")
	require.NoError(t, err)
	assert.Equal(t, "c1", deletedID)
}

func TestHTTPClient_GetControl_NotFound(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	defer server.Close()

	_, err := client.GetControl(context.Background(), "nonexistent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

func TestHTTPClient_CreateControl_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, writeErr := w.Write([]byte("validation failed"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	_, err := client.CreateControl(context.Background(), &AHQControl{Name: "Bad"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "422")
}

func TestHTTPClient_UpdateControl_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, writeErr := w.Write([]byte("forbidden"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.UpdateControl(context.Background(), "c1", &AHQControl{Name: "Fail"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "403")
}

func TestHTTPClient_DeleteControl_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, writeErr := w.Write([]byte("not found"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.DeleteControl(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestHTTPClient_EvidenceTasksCRUD(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	var createdBody, updatedBody []byte
	var deletedID string

	mux.HandleFunc("/api/v1/evidence_tasks", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.Equal(t, "1", r.URL.Query().Get("page"))
			assert.Equal(t, "25", r.URL.Query().Get("per_page"))
			assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
				Data: json.RawMessage(`[{"id":"t1","title":"Task One"},{"id":"t2","title":"Task Two"}]`),
				Meta: &apiMeta{Page: 1, PerPage: 25, Total: 2},
			}))
		case "POST":
			createdBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]string{"id": "t-new-1"},
			}))
		}
	})

	mux.HandleFunc("/api/v1/evidence_tasks/t1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.NoError(t, json.NewEncoder(w).Encode(AHQEvidenceTask{ID: "t1", Title: "Task One", Status: "active"}))
		case "PUT":
			updatedBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		case "DELETE":
			deletedID = "t1"
			w.WriteHeader(http.StatusNoContent)
		}
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL, APIKey: "test-api-key"})

	tasks, total, err := client.ListEvidenceTasks(context.Background(), 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, tasks, 2)
	assert.Equal(t, "t1", tasks[0].ID)

	task, err := client.GetEvidenceTask(context.Background(), "t1")
	require.NoError(t, err)
	assert.Equal(t, "Task One", task.Title)

	id, err := client.CreateEvidenceTask(context.Background(), &AHQEvidenceTask{Title: "New Task"})
	require.NoError(t, err)
	assert.Equal(t, "t-new-1", id)
	assert.Contains(t, string(createdBody), "New Task")

	err = client.UpdateEvidenceTask(context.Background(), "t1", &AHQEvidenceTask{Title: "Updated Task"})
	require.NoError(t, err)
	assert.Contains(t, string(updatedBody), "Updated Task")

	err = client.DeleteEvidenceTask(context.Background(), "t1")
	require.NoError(t, err)
	assert.Equal(t, "t1", deletedID)
}

func TestHTTPClient_GetEvidenceTask_NotFound(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	defer server.Close()

	_, err := client.GetEvidenceTask(context.Background(), "nonexistent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

func TestHTTPClient_CreateEvidenceTask_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, writeErr := w.Write([]byte("validation failed"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	_, err := client.CreateEvidenceTask(context.Background(), &AHQEvidenceTask{Title: "Bad"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "422")
}

func TestHTTPClient_UpdateEvidenceTask_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, writeErr := w.Write([]byte("forbidden"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.UpdateEvidenceTask(context.Background(), "t1", &AHQEvidenceTask{Title: "Fail"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "403")
}

func TestHTTPClient_DeleteEvidenceTask_Error(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, writeErr := w.Write([]byte("not found"))
		assert.NoError(t, writeErr)
	})
	defer server.Close()

	err := client.DeleteEvidenceTask(context.Background(), "nonexistent")
	assert.Error(t, err)
}

// oversizedAnswerBytes sits just past the 64 MiB cap the client enforces.
const oversizedAnswerBytes = int64(65 << 20)

func serveOversizedAnswer(w http.ResponseWriter) {
	chunk := make([]byte, 64<<10)
	for written := int64(0); written < oversizedAnswerBytes; {
		n := min(int(oversizedAnswerBytes-written), len(chunk))
		if _, writeErr := w.Write(chunk[:n]); writeErr != nil {
			return
		}
		written += int64(n)
	}
}

func TestHTTPClient_OversizedResponseRejected(t *testing.T) {
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		serveOversizedAnswer(w)
	})
	defer server.Close()

	t.Run("doGet", func(t *testing.T) {
		_, _, err := client.doGet(context.Background(), server.URL+"/api/v1/policies")
		assert.ErrorIs(t, err, utils.ErrBodyTooLarge)
	})

	t.Run("send", func(t *testing.T) {
		err := client.send(context.Background(), http.MethodPost, "policies", "pol_1", "POST", "policy", nil)
		assert.ErrorIs(t, err, utils.ErrBodyTooLarge)
	})
}
