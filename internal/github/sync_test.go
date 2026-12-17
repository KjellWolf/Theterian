package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSyncReadsYamlBlobsAndSkipsOtherFiles(t *testing.T) {
	content := []byte("apiVersion: thetherian/v1\nkind: Bundle\n")
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/repos/acme/ops/git/trees/main":
			_ = json.NewEncoder(response).Encode(treeResponse{Tree: []fileEntry{{Path: "runbooks/site.yaml", Type: "blob"}, {Path: "README.md", Type: "blob"}}})
		case "/repos/acme/ops/contents/runbooks/site.yaml":
			_ = json.NewEncoder(response).Encode(contentResponse{Content: base64.StdEncoding.EncodeToString(content), Encoding: "base64"})
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()
	var imported []string
	names, err := (Client{APIBase: server.URL}).Sync(context.Background(), "acme/ops", "main", func(value []byte) (string, error) {
		imported = append(imported, string(value))
		return "site", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != "site" || len(imported) != 1 || string(content) != imported[0] {
		t.Fatalf("unexpected sync result: %#v %#v", names, imported)
	}
}

func TestSyncRejectsInvalidRepository(t *testing.T) {
	_, err := (Client{}).Sync(context.Background(), "not-a-repository", "main", func([]byte) (string, error) { return "", nil })
	if err == nil {
		t.Fatal("invalid repository accepted")
	}
}
