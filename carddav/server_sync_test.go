package carddav

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emersion/go-vcard"
	"github.com/emersion/go-webdav"
)

// syncBackend is testBackend with one address book, sync, changes and
// deletes, recording what it was asked. It needs no context values.
type syncBackend struct {
	testBackend
	updated *AddressBook
	deleted []string
}

const syncBookPath = "/user/contacts/a/"

func (*syncBackend) CurrentUserPrincipal(ctx context.Context) (string, error) {
	return "/user/", nil
}

func (*syncBackend) AddressBookHomeSetPath(ctx context.Context) (string, error) {
	return "/user/contacts/", nil
}

func (*syncBackend) ListAddressBooks(ctx context.Context) ([]AddressBook, error) {
	return []AddressBook{{Path: syncBookPath, Name: "A", SyncToken: "2"}}, nil
}

func (b *syncBackend) GetAddressBook(ctx context.Context, path string) (*AddressBook, error) {
	if path != syncBookPath {
		return nil, webdav.NewHTTPError(404, fmt.Errorf("not found"))
	}
	return &AddressBook{Path: syncBookPath, Name: "A", SyncToken: "2"}, nil
}

func (*syncBackend) GetAddressObject(ctx context.Context, path string, req *AddressDataRequest) (*AddressObject, error) {
	if path != syncBookPath+"one.vcf" {
		return nil, webdav.NewHTTPError(404, fmt.Errorf("not found"))
	}
	card, err := vcard.NewDecoder(strings.NewReader(aliceData)).Decode()
	if err != nil {
		return nil, err
	}
	return &AddressObject{Path: path, ETag: "e1", Card: card}, nil
}

func (b *syncBackend) SyncAddressBook(ctx context.Context, path string, query *SyncQuery) (*SyncResponse, error) {
	switch query.SyncToken {
	case "":
		ao, err := b.GetAddressObject(ctx, syncBookPath+"one.vcf", nil)
		if err != nil {
			return nil, err
		}
		return &SyncResponse{SyncToken: "2", Updated: []AddressObject{*ao}}, nil
	case "1":
		return &SyncResponse{SyncToken: "2", Deleted: []string{syncBookPath + "gone.vcf"}}, nil
	}
	return nil, ErrInvalidSyncToken
}

func (b *syncBackend) UpdateAddressBook(ctx context.Context, ab *AddressBook) error {
	b.updated = ab
	return nil
}

func (b *syncBackend) DeleteAddressObject(ctx context.Context, path string) error {
	b.deleted = append(b.deleted, path)
	return nil
}

// noSyncBackend hides the optional interfaces.
type noSyncBackend struct{ Backend }

func serve(t *testing.T, backend Backend, method, path, body string, header ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/xml")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	(&Handler{Backend: backend}).ServeHTTP(w, req)
	data, err := io.ReadAll(w.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return w.Code, string(data)
}

const syncCollectionRequest = `<?xml version="1.0" encoding="utf-8"?>
<d:sync-collection xmlns:d="DAV:">
  <d:sync-token>%s</d:sync-token>
  <d:sync-level>1</d:sync-level>
  <d:prop><d:getetag/></d:prop>
</d:sync-collection>`

func TestSyncCollection(t *testing.T) {
	b := &syncBackend{}

	code, resp := serve(t, b, "REPORT", syncBookPath, strings.Replace(syncCollectionRequest, "%s", "", 1))
	if code != http.StatusMultiStatus {
		t.Fatalf("first sync: status %d, response:\n%s", code, resp)
	}
	for _, want := range []string{syncBookPath + "one.vcf", "e1", "<sync-token>2</sync-token>"} {
		if !strings.Contains(resp, want) {
			t.Errorf("first sync: %q not in response:\n%s", want, resp)
		}
	}

	code, resp = serve(t, b, "REPORT", syncBookPath, strings.Replace(syncCollectionRequest, "%s", "1", 1))
	if code != http.StatusMultiStatus || !strings.Contains(resp, syncBookPath+"gone.vcf") || !strings.Contains(resp, "404") {
		t.Errorf("sync from 1: status %d, want the deleted object as 404, response:\n%s", code, resp)
	}

	code, resp = serve(t, b, "REPORT", syncBookPath, strings.Replace(syncCollectionRequest, "%s", "unknown", 1))
	if code != http.StatusForbidden || !strings.Contains(resp, "valid-sync-token") {
		t.Errorf("unknown token: status %d, want 403 valid-sync-token, response:\n%s", code, resp)
	}

	code, _ = serve(t, noSyncBackend{b}, "REPORT", syncBookPath, strings.Replace(syncCollectionRequest, "%s", "", 1))
	if code != http.StatusForbidden {
		t.Errorf("backend without sync: status %d, want 403", code)
	}
}

func TestSyncCollectionClient(t *testing.T) {
	srv := httptest.NewServer(&Handler{Backend: &syncBackend{}})
	defer srv.Close()
	client, err := NewClient(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.SyncCollection(context.Background(), syncBookPath, &SyncQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SyncToken != "2" || len(resp.Updated) != 1 || resp.Updated[0].Path != syncBookPath+"one.vcf" {
		t.Errorf("client sync: %+v", resp)
	}
	resp, err = client.SyncCollection(context.Background(), syncBookPath, &SyncQuery{SyncToken: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Deleted) != 1 || resp.Deleted[0] != syncBookPath+"gone.vcf" {
		t.Errorf("client sync from 1: %+v", resp)
	}
}

func TestPropFindAddressBookSyncProps(t *testing.T) {
	const body = `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/">
  <d:prop><d:sync-token/><cs:getctag/><d:supported-report-set/></d:prop>
</d:propfind>`
	code, resp := serve(t, &syncBackend{}, "PROPFIND", syncBookPath, body, "Depth", "0")
	if code != http.StatusMultiStatus {
		t.Fatalf("status %d", code)
	}
	for _, want := range []string{"<sync-token xmlns=\"DAV:\">2</sync-token>", "<getctag xmlns=\"http://calendarserver.org/ns/\">2</getctag>", "sync-collection", "addressbook-multiget"} {
		if !strings.Contains(resp, want) {
			t.Errorf("%q not in response:\n%s", want, resp)
		}
	}
}

func TestPropPatchAddressBook(t *testing.T) {
	const set = `<d:propertyupdate xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav">
  <d:set><d:prop><d:displayname>Renamed</d:displayname><c:addressbook-description>Friends</c:addressbook-description></d:prop></d:set>
</d:propertyupdate>`
	b := &syncBackend{}
	code, resp := serve(t, b, "PROPPATCH", syncBookPath, set)
	if code != http.StatusMultiStatus || b.updated == nil || b.updated.Name != "Renamed" || b.updated.Description != "Friends" {
		t.Fatalf("status %d, updated %+v, response:\n%s", code, b.updated, resp)
	}

	const mixed = `<d:propertyupdate xmlns:d="DAV:" xmlns:x="urn:example">
  <d:set><d:prop><d:displayname>Renamed</d:displayname><x:other>1</x:other></d:prop></d:set>
</d:propertyupdate>`
	b = &syncBackend{}
	code, resp = serve(t, b, "PROPPATCH", syncBookPath, mixed)
	if code != http.StatusMultiStatus || b.updated != nil {
		t.Fatalf("mixed: status %d, updated %+v", code, b.updated)
	}
	if !strings.Contains(resp, "403") || !strings.Contains(resp, "424") {
		t.Errorf("mixed: want 403 for the unknown property and 424 for the name, response:\n%s", resp)
	}
}

func TestDeleteAddressObjectIfMatch(t *testing.T) {
	b := &syncBackend{}
	if code, _ := serve(t, b, "DELETE", syncBookPath+"one.vcf", "", "If-Match", `"old"`); code != http.StatusPreconditionFailed || len(b.deleted) != 0 {
		t.Errorf("stale If-Match: status %d, deleted %v, want 412 and nothing deleted", code, b.deleted)
	}
	if code, _ := serve(t, b, "DELETE", syncBookPath+"one.vcf", "", "If-Match", `"e1"`); code != http.StatusNoContent || len(b.deleted) != 1 {
		t.Errorf("current If-Match: status %d, deleted %v", code, b.deleted)
	}
	if code, _ := serve(t, b, "DELETE", syncBookPath+"one.vcf", ""); code != http.StatusNoContent || len(b.deleted) != 2 {
		t.Errorf("no If-Match: status %d, deleted %v", code, b.deleted)
	}
}
