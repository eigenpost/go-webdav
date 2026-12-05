package caldav

import (
	"context"
	"fmt"
	"io"
	"io/ioutil"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

var propFindSupportedCalendarComponentRequest = `
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
     <c:supported-calendar-component-set />
  </d:prop>
</d:propfind>
`

var testPropFindSupportedCalendarComponentCases = map[*Calendar][]string{
	&Calendar{Path: "/user/calendars/cal"}:                                                     []string{"VEVENT"},
	&Calendar{Path: "/user/calendars/cal", SupportedComponentSet: []string{"VTODO"}}:           []string{"VTODO"},
	&Calendar{Path: "/user/calendars/cal", SupportedComponentSet: []string{"VEVENT", "VTODO"}}: []string{"VEVENT", "VTODO"},
}

func TestPropFindSupportedCalendarComponent(t *testing.T) {
	for calendar, expected := range testPropFindSupportedCalendarComponentCases {
		req := httptest.NewRequest("PROPFIND", calendar.Path, nil)
		req.Body = io.NopCloser(strings.NewReader(propFindSupportedCalendarComponentRequest))
		req.Header.Set("Content-Type", "application/xml")
		w := httptest.NewRecorder()
		handler := Handler{Backend: testBackend{calendars: []Calendar{*calendar}}}
		handler.ServeHTTP(w, req)

		res := w.Result()
		defer res.Body.Close()
		data, err := ioutil.ReadAll(res.Body)
		if err != nil {
			t.Error(err)
		}
		resp := string(data)
		for _, comp := range expected {
			// Would be nicer to do a proper XML-decoding here, but this is probably good enough for now.
			if !strings.Contains(resp, comp) {
				t.Errorf("Expected component: %v not found in response:\n%v", comp, resp)
			}
		}
	}
}

var propFindUserPrincipal = `
<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:">
  <A:prop>
    <A:current-user-principal/>
    <A:principal-URL/>
    <A:resourcetype/>
  </A:prop>
</A:propfind>
`

func TestPropFindRoot(t *testing.T) {
	req := httptest.NewRequest("PROPFIND", "/", strings.NewReader(propFindUserPrincipal))
	req.Header.Set("Content-Type", "application/xml")
	w := httptest.NewRecorder()
	calendar := &Calendar{}
	handler := Handler{Backend: testBackend{calendars: []Calendar{*calendar}}}
	handler.ServeHTTP(w, req)

	res := w.Result()
	defer res.Body.Close()
	data, err := ioutil.ReadAll(res.Body)
	if err != nil {
		t.Error(err)
	}
	resp := string(data)
	if !strings.Contains(resp, `<current-user-principal xmlns="DAV:"><href>/user/</href></current-user-principal>`) {
		t.Errorf("No user-principal returned when doing a PROPFIND against root, response:\n%s", resp)
	}
}

var reportCalendarData = `
<?xml version="1.0" encoding="UTF-8"?>
<B:calendar-multiget xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav">
  <A:prop>
    <B:calendar-data/>
  </A:prop>
  <A:href>%s</A:href>
</B:calendar-multiget>
`

func TestMultiCalendarBackend(t *testing.T) {
	calendarB := Calendar{Path: "/user/calendars/b", SupportedComponentSet: []string{"VTODO"}}
	calendars := []Calendar{
		Calendar{Path: "/user/calendars/a"},
		calendarB,
	}
	eventSummary := "This is a todo"
	event := ical.NewEvent()
	event.Name = ical.CompToDo
	event.Props.SetText(ical.PropUID, "46bbf47a-1861-41a3-ae06-8d8268c6d41e")
	event.Props.SetDateTime(ical.PropDateTimeStamp, time.Now())
	event.Props.SetText(ical.PropSummary, eventSummary)
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//xyz Corp//NONSGML PDA Calendar Version 1.0//EN")
	cal.Children = []*ical.Component{
		event.Component,
	}
	object := CalendarObject{
		Path: "/user/calendars/b/test.ics",
		Data: cal,
	}
	req := httptest.NewRequest("PROPFIND", "/user/calendars/", strings.NewReader(propFindUserPrincipal))
	req.Header.Set("Content-Type", "application/xml")
	w := httptest.NewRecorder()
	handler := Handler{Backend: testBackend{
		calendars: calendars,
		objectMap: map[string][]CalendarObject{
			calendarB.Path: []CalendarObject{object},
		},
	}}
	handler.ServeHTTP(w, req)

	res := w.Result()
	defer res.Body.Close()
	data, err := ioutil.ReadAll(res.Body)
	if err != nil {
		t.Error(err)
	}
	resp := string(data)
	for _, calendar := range calendars {
		if !strings.Contains(resp, fmt.Sprintf(`<response xmlns="DAV:"><href>%s</href>`, calendar.Path)) {
			t.Errorf("Calendar: %v not returned in PROPFIND, response:\n%s", calendar, resp)
		}
	}

	// Now do a PROPFIND for the last calendar
	req = httptest.NewRequest("PROPFIND", calendarB.Path, strings.NewReader(propFindSupportedCalendarComponentRequest))
	req.Header.Set("Content-Type", "application/xml")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	res = w.Result()
	defer res.Body.Close()
	data, err = ioutil.ReadAll(res.Body)
	if err != nil {
		t.Error(err)
	}
	resp = string(data)
	if !strings.Contains(resp, "VTODO") {
		t.Errorf("Expected component: VTODO not found in response:\n%v", resp)
	}
	if !strings.Contains(resp, object.Path) {
		t.Errorf("Expected calendar object: %v not found in response:\n%v", object, resp)
	}

	// Now do a REPORT to get the actual data for the event
	req = httptest.NewRequest("REPORT", calendarB.Path, strings.NewReader(fmt.Sprintf(reportCalendarData, object.Path)))
	req.Header.Set("Content-Type", "application/xml")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	res = w.Result()
	defer res.Body.Close()
	data, err = ioutil.ReadAll(res.Body)
	if err != nil {
		t.Error(err)
	}
	resp = string(data)
	if !strings.Contains(resp, fmt.Sprintf("SUMMARY:%s", eventSummary)) {
		t.Errorf("ICAL content not properly returned in response:\n%v", resp)
	}
}

type testBackend struct {
	calendars []Calendar
	objectMap map[string][]CalendarObject
}

func (t testBackend) CreateCalendar(ctx context.Context, calendar *Calendar) error {
	return nil
}

func (t testBackend) ListCalendars(ctx context.Context) ([]Calendar, error) {
	return t.calendars, nil
}

func (t testBackend) GetCalendar(ctx context.Context, path string) (*Calendar, error) {
	for _, cal := range t.calendars {
		if cal.Path == path {
			return &cal, nil
		}
	}
	return nil, fmt.Errorf("Calendar for path: %s not found", path)
}

func (t testBackend) CalendarHomeSetPath(ctx context.Context) (string, error) {
	return "/user/calendars/", nil
}

func (t testBackend) CurrentUserPrincipal(ctx context.Context) (string, error) {
	return "/user/", nil
}

func (t testBackend) DeleteCalendarObject(ctx context.Context, path string) error {
	return nil
}

func (t testBackend) GetCalendarObject(ctx context.Context, path string, req *CalendarCompRequest) (*CalendarObject, error) {
	for _, objs := range t.objectMap {
		for _, obj := range objs {
			if obj.Path == path {
				return &obj, nil
			}
		}
	}
	return nil, fmt.Errorf("Couldn't find calendar object at: %s", path)
}

func (t testBackend) PutCalendarObject(ctx context.Context, path string, calendar *ical.Calendar, opts *PutCalendarObjectOptions) (*CalendarObject, error) {
	return nil, nil
}

func (t testBackend) ListCalendarObjects(ctx context.Context, path string, req *CalendarCompRequest) ([]CalendarObject, error) {
	return t.objectMap[path], nil
}

func (t testBackend) QueryCalendarObjects(ctx context.Context, path string, query *CalendarQuery) ([]CalendarObject, error) {
	return nil, nil
}

func TestFindCalendarsColor(t *testing.T) {
	h := Handler{Backend: testBackend{calendars: []Calendar{
		{Path: "/user/calendars/a/", Color: "#FF2968FF"},
		{Path: "/user/calendars/b/"},
	}}}
	srv := httptest.NewServer(&h)
	defer srv.Close()

	c, err := NewClient(nil, srv.URL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	cals, err := c.FindCalendars(context.Background(), "/user/calendars/")
	if err != nil {
		t.Fatalf("FindCalendars: %v", err)
	}

	want := map[string]string{
		"/user/calendars/a/": "#FF2968FF",
		"/user/calendars/b/": "",
	}
	if len(cals) != len(want) {
		t.Fatalf("got %d calendars, want %d", len(cals), len(want))
	}
	for _, cal := range cals {
		if cal.Color != want[cal.Path] {
			t.Errorf("%s: Color = %q, want %q", cal.Path, cal.Color, want[cal.Path])
		}
	}
}

// deleteRecorder is the test backend, noting the objects it is asked to delete.
type deleteRecorder struct {
	testBackend
	deleted *[]string
}

func (d deleteRecorder) DeleteCalendarObject(ctx context.Context, path string) error {
	*d.deleted = append(*d.deleted, path)
	return nil
}

// A DELETE that names the ETag the client last read is refused once the object has changed, as
// a PUT is: the backend's delete takes no conditions, so the handler checks them.
func TestDeleteCalendarObjectIfMatch(t *testing.T) {
	const path = "/user/calendars/a/event.ics"
	var deleted []string
	handler := Handler{Backend: deleteRecorder{
		testBackend: testBackend{
			calendars: []Calendar{{Path: "/user/calendars/a/"}},
			objectMap: map[string][]CalendarObject{
				"/user/calendars/a/": {{Path: path, ETag: "current"}},
			},
		},
		deleted: &deleted,
	}}
	for _, tc := range []struct {
		ifMatch string
		status  int
		deletes bool
	}{
		{`"stale"`, 412, false},
		{`"current"`, 204, true},
		{`*`, 204, true},
		{"", 204, true},
	} {
		deleted = nil
		req := httptest.NewRequest("DELETE", path, nil)
		if tc.ifMatch != "" {
			req.Header.Set("If-Match", tc.ifMatch)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status || (len(deleted) == 1) != tc.deletes {
			t.Errorf("If-Match %q: status %d, deleted %v; want %d, deleted %v", tc.ifMatch, w.Code, deleted, tc.status, tc.deletes)
		}
	}
}

type createRecorder struct {
	testBackend
	created *[]Calendar
}

func (c createRecorder) CreateCalendar(ctx context.Context, cal *Calendar) error {
	*c.created = append(*c.created, *cal)
	for _, name := range cal.SupportedComponentSet {
		if name == "VEVENT" {
			return nil
		}
	}
	if len(cal.SupportedComponentSet) == 0 {
		return nil
	}
	return NewPreconditionError(PreconditionSupportedCalendarComponent)
}

// MKCALENDAR passes the components the client asks for, so a backend that keeps events alone can
// refuse a task list (iOS makes one with VTODO only) instead of creating a calendar the client then
// doesn't recognise and makes again.
func TestMkcalendarSupportedComponentSet(t *testing.T) {
	const body = `<?xml version="1.0" encoding="UTF-8"?>
<B:mkcalendar xmlns:B="urn:ietf:params:xml:ns:caldav"><A:set xmlns:A="DAV:"><A:prop>
<A:displayname>Tasks</A:displayname>
<B:supported-calendar-component-set><B:comp name="%s"/></B:supported-calendar-component-set>
</A:prop></A:set></B:mkcalendar>`
	for _, tc := range []struct {
		comp   string
		status int
	}{
		{"VTODO", 409},
		{"VEVENT", 201},
	} {
		var created []Calendar
		handler := Handler{Backend: createRecorder{testBackend: testBackend{}, created: &created}}
		req := httptest.NewRequest("MKCALENDAR", "/user/calendars/new/", strings.NewReader(fmt.Sprintf(body, tc.comp)))
		req.Header.Set("Content-Type", "text/xml")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d: %s", tc.comp, w.Code, tc.status, w.Body.String())
		}
		if len(created) != 1 || len(created[0].SupportedComponentSet) != 1 || created[0].SupportedComponentSet[0] != tc.comp {
			t.Errorf("%s: backend saw %+v", tc.comp, created)
		}
		if tc.status == 409 && !strings.Contains(w.Body.String(), "supported-calendar-component") {
			t.Errorf("%s: no precondition in %s", tc.comp, w.Body.String())
		}
	}
}
