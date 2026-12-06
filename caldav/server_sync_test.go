package caldav

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

// syncBackend is testBackend with sync, calendar changes and deletes, recording
// what it was asked.
type syncBackend struct {
	testBackend
	created        *Calendar
	updated        *Calendar
	deletedCal     string
	deletedObjects *[]string
}

func newSyncBackend() *syncBackend {
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//test//EN")
	event := ical.NewEvent()
	event.Props.SetText(ical.PropUID, "uid-1")
	event.Props.SetDateTime(ical.PropDateTimeStamp, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	event.Props.SetDateTime(ical.PropDateTimeStart, time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC))
	cal.Children = []*ical.Component{event.Component}
	return &syncBackend{
		testBackend: testBackend{
			calendars: []Calendar{{Path: "/user/calendars/a/", Name: "A", SyncToken: "2"}},
			objectMap: map[string][]CalendarObject{
				"/user/calendars/a/": {{Path: "/user/calendars/a/one.ics", ETag: "e1", Data: cal}},
			},
		},
		deletedObjects: new([]string),
	}
}

func (b *syncBackend) SyncCalendar(ctx context.Context, path string, query *SyncQuery) (*SyncResponse, error) {
	switch query.SyncToken {
	case "":
		return &SyncResponse{SyncToken: "2", Updated: b.objectMap[path]}, nil
	case "1":
		return &SyncResponse{SyncToken: "2", Deleted: []string{"/user/calendars/a/gone.ics"}}, nil
	}
	return nil, ErrInvalidSyncToken
}

func (b *syncBackend) CreateCalendar(ctx context.Context, cal *Calendar) error {
	b.created = cal
	return nil
}

func (b *syncBackend) UpdateCalendar(ctx context.Context, cal *Calendar) error {
	b.updated = cal
	return nil
}

func (b *syncBackend) DeleteCalendar(ctx context.Context, path string) error {
	b.deletedCal = path
	return nil
}

func (b *syncBackend) DeleteCalendarObject(ctx context.Context, path string) error {
	*b.deletedObjects = append(*b.deletedObjects, path)
	return nil
}

func serve(t *testing.T, backend Backend, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/xml")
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
	b := newSyncBackend()

	code, resp := serve(t, b, "REPORT", "/user/calendars/a/", strings.Replace(syncCollectionRequest, "%s", "", 1))
	if code != http.StatusMultiStatus {
		t.Fatalf("first sync: status %d, response:\n%s", code, resp)
	}
	for _, want := range []string{"/user/calendars/a/one.ics", "e1", "<sync-token>2</sync-token>"} {
		if !strings.Contains(resp, want) {
			t.Errorf("first sync: %q not in response:\n%s", want, resp)
		}
	}

	code, resp = serve(t, b, "REPORT", "/user/calendars/a/", strings.Replace(syncCollectionRequest, "%s", "1", 1))
	if code != http.StatusMultiStatus || !strings.Contains(resp, "/user/calendars/a/gone.ics") || !strings.Contains(resp, "404") {
		t.Errorf("sync from 1: status %d, want the deleted object as 404, response:\n%s", code, resp)
	}

	code, resp = serve(t, b, "REPORT", "/user/calendars/a/", strings.Replace(syncCollectionRequest, "%s", "unknown", 1))
	if code != http.StatusForbidden || !strings.Contains(resp, "valid-sync-token") {
		t.Errorf("unknown token: status %d, want 403 valid-sync-token, response:\n%s", code, resp)
	}

	code, _ = serve(t, newSyncBackend().testBackend, "REPORT", "/user/calendars/a/", strings.Replace(syncCollectionRequest, "%s", "", 1))
	if code != http.StatusForbidden {
		t.Errorf("backend without sync: status %d, want 403", code)
	}
}

func TestSyncCollectionClient(t *testing.T) {
	srv := httptest.NewServer(&Handler{Backend: newSyncBackend()})
	defer srv.Close()
	client, err := NewClient(nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.SyncCollection(context.Background(), "/user/calendars/a/", &SyncQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SyncToken != "2" || len(resp.Updated) != 1 || resp.Updated[0].Path != "/user/calendars/a/one.ics" {
		t.Errorf("client sync: %+v", resp)
	}
	resp, err = client.SyncCollection(context.Background(), "/user/calendars/a/", &SyncQuery{SyncToken: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Deleted) != 1 || resp.Deleted[0] != "/user/calendars/a/gone.ics" {
		t.Errorf("client sync from 1: %+v", resp)
	}
}

func TestPropFindCalendarSyncProps(t *testing.T) {
	const body = `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/">
  <d:prop><d:sync-token/><cs:getctag/><d:supported-report-set/></d:prop>
</d:propfind>`
	code, resp := serve(t, newSyncBackend(), "PROPFIND", "/user/calendars/a/", body)
	if code != http.StatusMultiStatus {
		t.Fatalf("status %d", code)
	}
	for _, want := range []string{"<sync-token xmlns=\"DAV:\">2</sync-token>", "<getctag xmlns=\"http://calendarserver.org/ns/\">2</getctag>", "sync-collection", "calendar-multiget"} {
		if !strings.Contains(resp, want) {
			t.Errorf("%q not in response:\n%s", want, resp)
		}
	}
}

func TestMkcalendar(t *testing.T) {
	const body = `<c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="http://apple.com/ns/ical/">
  <d:set><d:prop>
    <d:displayname>Work</d:displayname>
    <c:calendar-description>Meetings</c:calendar-description>
    <a:calendar-color>#3b82f6</a:calendar-color>
  </d:prop></d:set>
</c:mkcalendar>`
	b := newSyncBackend()
	code, resp := serve(t, b, "MKCALENDAR", "/user/calendars/work/", body)
	if code != http.StatusCreated {
		t.Fatalf("status %d, response:\n%s", code, resp)
	}
	if b.created == nil || b.created.Path != "/user/calendars/work/" || b.created.Name != "Work" || b.created.Description != "Meetings" || b.created.Color != "#3b82f6" {
		t.Errorf("created %+v", b.created)
	}

	code, _ = serve(t, newSyncBackend(), "MKCALENDAR", "/user/calendars/work/x.ics", "")
	if code != http.StatusForbidden {
		t.Errorf("mkcalendar on an object path: status %d, want 403", code)
	}
}

func TestPropPatchCalendar(t *testing.T) {
	const set = `<d:propertyupdate xmlns:d="DAV:" xmlns:a="http://apple.com/ns/ical/">
  <d:set><d:prop><d:displayname>Renamed</d:displayname><a:calendar-color>#ff0000</a:calendar-color></d:prop></d:set>
</d:propertyupdate>`
	b := newSyncBackend()
	code, resp := serve(t, b, "PROPPATCH", "/user/calendars/a/", set)
	if code != http.StatusMultiStatus || b.updated == nil || b.updated.Name != "Renamed" || b.updated.Color != "#ff0000" {
		t.Fatalf("status %d, updated %+v, response:\n%s", code, b.updated, resp)
	}

	// What an iPhone sends after reordering its calendars.
	const order = `<d:propertyupdate xmlns:d="DAV:" xmlns:a="http://apple.com/ns/ical/">
  <d:set><d:prop><a:calendar-order>3</a:calendar-order></d:prop></d:set>
</d:propertyupdate>`
	b = newSyncBackend()
	code, resp = serve(t, b, "PROPPATCH", "/user/calendars/a/", order)
	if code != http.StatusMultiStatus || b.updated == nil || b.updated.Order != "3" || strings.Contains(resp, "403") {
		t.Fatalf("order: status %d, updated %+v, response:\n%s", code, b.updated, resp)
	}

	const mixed = `<d:propertyupdate xmlns:d="DAV:" xmlns:x="urn:example">
  <d:set><d:prop><d:displayname>Renamed</d:displayname><x:other>1</x:other></d:prop></d:set>
</d:propertyupdate>`
	b = newSyncBackend()
	code, resp = serve(t, b, "PROPPATCH", "/user/calendars/a/", mixed)
	if code != http.StatusMultiStatus || b.updated != nil {
		t.Fatalf("mixed: status %d, updated %+v", code, b.updated)
	}
	if !strings.Contains(resp, "403") || !strings.Contains(resp, "424") {
		t.Errorf("mixed: want 403 for the unknown property and 424 for the name, response:\n%s", resp)
	}
}

func TestDeleteCalendar(t *testing.T) {
	b := newSyncBackend()
	if code, _ := serve(t, b, "DELETE", "/user/calendars/a/", ""); code != http.StatusNoContent || b.deletedCal != "/user/calendars/a/" {
		t.Errorf("delete calendar: status %d, deleted %q", code, b.deletedCal)
	}
	if code, _ := serve(t, b, "DELETE", "/user/calendars/a/one.ics", ""); code != http.StatusNoContent || len(*b.deletedObjects) != 1 {
		t.Errorf("delete object: status %d, deleted %v", code, *b.deletedObjects)
	}
}
