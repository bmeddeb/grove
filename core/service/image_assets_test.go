package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentImageAssetAuthorizationAndRetention(t *testing.T) {
	ts, st, tenant, owner, token := setup3(t)
	createDocument := func() string {
		t.Helper()
		status, result := doBearer(t, ts, "POST", "/v1/documents", token, map[string]any{"tenantId": tenant, "title": "Images"})
		if status != http.StatusCreated {
			t.Fatalf("create document: %d %v", status, result)
		}
		return result["ID"].(string)
	}
	docID, otherDocID := createDocument(), createDocument()
	docPath := "/v1/documents/" + docID
	initial, err := st.GetVersion(docID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	upload := func(tenantID, mediaType string, data []byte) string {
		t.Helper()
		status, result := doBearer(t, ts, "POST", "/v1/assets", token, map[string]any{
			"tenantId": tenantID, "mediaType": mediaType, "dataBase64": base64.StdEncoding.EncodeToString(data),
		})
		if status != http.StatusCreated {
			t.Fatalf("upload asset: %d %v", status, result)
		}
		return result["ID"].(string)
	}
	assetID := upload(tenant, "image/png", encoded.Bytes())
	assetPath := docPath + "/assets/" + assetID
	if status, _ := doBearer(t, ts, "GET", assetPath, token, nil); status != http.StatusNotFound {
		t.Fatalf("unreferenced image status = %d", status)
	}
	otherTenant, err := st.CreateTenant("other tenant")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(otherTenant, owner, roleEditor); err != nil {
		t.Fatal(err)
	}
	for _, invalidAsset := range []string{
		upload(otherTenant, "image/png", encoded.Bytes()),
		upload(tenant, "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)),
	} {
		status, result := doBearer(t, ts, "POST", docPath+"/commands", token, map[string]any{
			"baseRevision": 1, "idempotencyKey": "invalid-" + invalidAsset,
			"command": document.Command{Type: document.CmdInsertImage, NewID: "image-1", AssetID: invalidAsset},
		})
		if status != http.StatusBadRequest || result["error"].(map[string]any)["code"] != document.CodeInvalidCommand {
			t.Fatalf("invalid image command: %d %v", status, result)
		}
		if pinned, err := st.AssetReferenced(invalidAsset); err != nil || pinned {
			t.Fatalf("invalid image reference = %v, %v", pinned, err)
		}
	}
	insert := map[string]any{
		"baseRevision": 1, "idempotencyKey": "image-insert",
		"command": document.Command{Type: document.CmdInsertImage, NewID: "image-1", AssetID: assetID, Alt: "Example"},
	}
	status, result := doBearer(t, ts, "POST", docPath+"/commands", token, insert)
	if status != http.StatusOK || result["revision"] != float64(2) {
		t.Fatalf("insert image: %d %v", status, result)
	}
	insertHash := result["hash"]
	if status, _ := doBearer(t, ts, "GET", "/v1/documents/"+otherDocID+"/assets/"+assetID, token, nil); status != http.StatusNotFound {
		t.Fatalf("image in unrelated document status = %d", status)
	}
	if status, _ := doBearer(t, ts, "GET", assetPath, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated image status = %d", status)
	}
	assertImageBytes := func() {
		t.Helper()
		req, err := http.NewRequest("GET", ts.URL+assetPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" ||
			res.Header.Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(data, encoded.Bytes()) {
			t.Fatalf("image response: %d %v %q", res.StatusCode, res.Header, data)
		}
	}
	assertImageBytes()
	status, result = doBearer(t, ts, "GET", docPath+"/export?format=pdf", token, nil)
	pdfBase64, _ := result["dataBase64"].(string)
	pdf, err := base64.StdEncoding.Strict().DecodeString(pdfBase64)
	if status != http.StatusOK || result["format"] != "pdf" || err != nil ||
		!bytes.HasPrefix(pdf, []byte("%PDF-")) || !bytes.Contains(pdf, []byte("/Subtype /Image")) {
		t.Fatalf("PDF export did not embed the pinned document image: status %d, format %v, decode %v", status, result["format"], err)
	}
	status, result = doBearer(t, ts, "POST", docPath+"/commands", token, map[string]any{
		"baseRevision": 2, "idempotencyKey": "image-remove",
		"command": document.Command{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "image-1"}},
	})
	if status != http.StatusOK || result["revision"] != float64(3) ||
		result["snapshot"].(map[string]any)["schemaVersion"] != float64(document.ImageSchemaVersion) {
		t.Fatalf("remove image: %d %v", status, result)
	}
	assertImageBytes()
	status, result = doBearer(t, ts, "DELETE", "/v1/assets/"+assetID, token, nil)
	if status != http.StatusBadRequest || result["error"].(map[string]any)["code"] != "asset_referenced" {
		t.Fatalf("historical image retention: %d %v", status, result)
	}
	status, result = doBearer(t, ts, "POST", docPath+"/commands", token, insert)
	if status != http.StatusOK || result["replayed"] != true || result["hash"] != insertHash {
		t.Fatalf("image command replay: %d %v", status, result)
	}
	stored, err := st.GetVersion(docID, 1)
	if err != nil || stored.ContentHash != initial.ContentHash || !bytes.Equal(stored.Snapshot, initial.Snapshot) {
		t.Fatalf("original revision changed: %+v %v", stored, err)
	}

	spoof := upload(tenant, "image/png", []byte("<html>not an image</html>"))
	authored, err := document.Apply(document.NewEnvelope(), document.Command{
		Type: document.CmdInsertImage, NewID: "image-2", AssetID: spoof,
	})
	if err != nil {
		t.Fatal(err)
	}
	status, result = doBearer(t, ts, "POST", "/v1/documents", token, map[string]any{"tenantId": tenant, "envelope": authored})
	if status != http.StatusCreated {
		t.Fatalf("create with image: %d %v", status, result)
	}
	spoofDocID := result["ID"].(string)
	if _, err := st.DocumentImageAsset(tenant, spoofDocID, spoof); err != nil {
		t.Fatalf("initial image reference: %v", err)
	}
	if status, _ := doBearer(t, ts, "GET", "/v1/documents/"+spoofDocID+"/assets/"+spoof, token, nil); status != http.StatusNotFound {
		t.Fatalf("mislabeled image status = %d", status)
	}
}
