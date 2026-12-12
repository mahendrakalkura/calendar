package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

type patchRequest struct {
	body    map[string]any
	ifMatch string
	method  string
	path    string
}

const (
	testCalendarID = "primary"
	testEmail      = "me@example.com"
	testEtag       = `"3181234567890000"`
	testEventID    = "event-1_20261205T100000Z"
	testMeetLink   = "https://meet.google.com/abc-defg-hij"
	testOtherEmail = "organizer@example.com"
)

// fakeCalendar starts a fake Calendar API that records the last request and answers with the given status and body.
func fakeCalendar(t *testing.T, status int, body string) (*calendar.Service, *patchRequest) {
	t.Helper()
	recorded := &patchRequest{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		recorded.method = r.Method
		recorded.path = r.URL.Path
		recorded.ifMatch = r.Header.Get("If-Match")
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		err = json.Unmarshal(raw, &recorded.body)
		if err != nil {
			t.Errorf("decode body %q: %v", raw, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, err = io.WriteString(w, body)
		if err != nil {
			t.Errorf("write response: %v", err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)

	service, err := calendar.NewService(
		context.Background(),
		option.WithEndpoint(fmt.Sprintf("%s/calendar/v3/", server.URL)),
		option.WithHTTPClient(server.Client()),
	)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return service, recorded
}

// invite builds a timed event with a meeting link from someone else with the account invited at the given response status.
func invite(status string, end time.Time) *calendar.Event {
	event := &calendar.Event{
		Attendees: []*calendar.EventAttendee{
			{Email: testOtherEmail, Organizer: true, ResponseStatus: responseAccepted},
			{Email: testEmail, ResponseStatus: status, Self: true},
		},
		End:         &calendar.EventDateTime{DateTime: end.Format(time.RFC3339)},
		Etag:        testEtag,
		HangoutLink: testMeetLink,
		Id:          testEventID,
		Organizer:   &calendar.EventOrganizer{Email: testOtherEmail},
		Status:      "confirmed",
		Summary:     "Planning",
	}
	return event
}

func TestAcceptInvite(t *testing.T) {
	service, recorded := fakeCalendar(t, http.StatusOK, `{"id": "event-1_20261205T100000Z"}`)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	item := invite(responseNeedsAction, now.Add(time.Hour))
	self, ok := needsAcceptance(item, now)
	if !ok {
		t.Fatal("needsAcceptance = false, want true")
	}

	err := acceptInvite(service, testCalendarID, item, self)
	if err != nil {
		t.Fatalf("acceptInvite: %v", err)
	}

	if recorded.method != http.MethodPatch {
		t.Errorf("method = %q, want %q", recorded.method, http.MethodPatch)
	}
	wantPath := fmt.Sprintf("/calendar/v3/calendars/%s/events/%s", testCalendarID, testEventID)
	if recorded.path != wantPath {
		t.Errorf("path = %q, want %q", recorded.path, wantPath)
	}
	if recorded.ifMatch != testEtag {
		t.Errorf("If-Match = %q, want %q", recorded.ifMatch, testEtag)
	}

	wantBody := map[string]any{
		"attendees": []any{
			map[string]any{"email": testEmail, "responseStatus": responseAccepted},
		},
		"attendeesOmitted": true,
	}
	got, err := json.Marshal(recorded.body)
	if err != nil {
		t.Fatalf("encode recorded body: %v", err)
	}
	want, err := json.Marshal(wantBody)
	if err != nil {
		t.Fatalf("encode wanted body: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("body = %s, want %s", got, want)
	}

	if self.ResponseStatus != responseAccepted {
		t.Errorf("self response = %q, want %q", self.ResponseStatus, responseAccepted)
	}
	if item.Attendees[0].ResponseStatus != responseAccepted || item.Attendees[0].Email != testOtherEmail {
		t.Errorf("other attendee changed: %+v", item.Attendees[0])
	}
}

func TestAcceptInvitePreconditionFailed(t *testing.T) {
	body := `{"error": {"code": 412, "message": "Precondition Failed", "errors": [{"domain": "global", "reason": "conditionNotMet", "message": "Precondition Failed"}]}}`
	service, recorded := fakeCalendar(t, http.StatusPreconditionFailed, body)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	item := invite(responseNeedsAction, now.Add(time.Hour))
	self, ok := needsAcceptance(item, now)
	if !ok {
		t.Fatal("needsAcceptance = false, want true")
	}

	err := acceptInvite(service, testCalendarID, item, self)
	if err == nil {
		t.Fatal("acceptInvite error = nil, want 412")
	}
	gerr := &googleapi.Error{}
	if !errors.As(err, &gerr) || gerr.Code != http.StatusPreconditionFailed {
		t.Errorf("error = %v, want googleapi 412", err)
	}
	if isInsufficientScopeError(err) {
		t.Error("412 reported as insufficient scope")
	}
	if recorded.ifMatch != testEtag {
		t.Errorf("If-Match = %q, want %q", recorded.ifMatch, testEtag)
	}
	if self.ResponseStatus != responseNeedsAction {
		t.Errorf("self response = %q, want %q", self.ResponseStatus, responseNeedsAction)
	}
}

func TestIsInsufficientScopeError(t *testing.T) {
	cases := []struct {
		err  error
		name string
		want bool
	}{
		{
			err:  nil,
			name: "nil",
			want: false,
		},
		{
			err: &googleapi.Error{
				Body:    `{"error": {"details": [{"reason": "ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`,
				Code:    http.StatusForbidden,
				Errors:  []googleapi.ErrorItem{{Message: "Insufficient Permission", Reason: "insufficientPermissions"}},
				Message: "Request had insufficient authentication scopes.",
			},
			name: "insufficient scope",
			want: true,
		},
		{
			err: &googleapi.Error{
				Code:    http.StatusForbidden,
				Errors:  []googleapi.ErrorItem{{Message: "Insufficient Permission", Reason: "insufficientPermissions"}},
				Message: "Insufficient Permission",
			},
			name: "insufficient permissions reason",
			want: true,
		},
		{
			err: &googleapi.Error{
				Code:    http.StatusForbidden,
				Errors:  []googleapi.ErrorItem{{Message: "Forbidden", Reason: "forbidden"}},
				Message: "Forbidden",
			},
			name: "other forbidden",
			want: false,
		},
		{
			err:  errors.New("oauth2: \"invalid_grant\""),
			name: "invalid grant",
			want: false,
		},
	}
	for _, item := range cases {
		got := isInsufficientScopeError(item.err)
		if got != item.want {
			t.Errorf("%s: isInsufficientScopeError = %t, want %t", item.name, got, item.want)
		}
	}
}

func TestNeedsAcceptance(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, loc)
	future := now.Add(time.Hour)

	cancelled := invite(responseNeedsAction, future)
	cancelled.Status = statusCancelled

	organizer := invite(responseNeedsAction, future)
	organizer.Organizer = &calendar.EventOrganizer{Email: testEmail, Self: true}

	othersOnly := invite(responseNeedsAction, future)
	othersOnly.Attendees = []*calendar.EventAttendee{
		{Email: testOtherEmail, ResponseStatus: responseNeedsAction},
	}

	noOrganizer := invite(responseNeedsAction, future)
	noOrganizer.Organizer = nil

	otherOffset := invite(responseNeedsAction, future)
	otherOffset.End = &calendar.EventDateTime{DateTime: "2026-12-05T01:31:00-05:00"}

	noAttendees := invite(responseNeedsAction, future)
	noAttendees.Attendees = nil

	noEnd := invite(responseNeedsAction, future)
	noEnd.End = nil

	allDayToday := invite(responseNeedsAction, future)
	allDayToday.End = &calendar.EventDateTime{Date: "2026-12-06"}

	allDayEnded := invite(responseNeedsAction, future)
	allDayEnded.End = &calendar.EventDateTime{Date: "2026-12-05"}

	noLink := invite(responseNeedsAction, future)
	noLink.HangoutLink = ""

	descriptionLink := invite(responseNeedsAction, future)
	descriptionLink.HangoutLink = ""
	descriptionLink.Description = "Join at https://example.zoom.us/j/123456789 please"

	conferenceLink := invite(responseNeedsAction, future)
	conferenceLink.HangoutLink = ""
	conferenceLink.ConferenceData = &calendar.ConferenceData{
		EntryPoints: []*calendar.EntryPoint{{EntryPointType: "video", Uri: "https://teams.microsoft.com/l/meetup-join/abc"}},
	}

	cases := []struct {
		item *calendar.Event
		name string
		want bool
	}{
		{item: invite(responseNeedsAction, future), name: "unanswered invite", want: true},
		{item: invite(responseAccepted, future), name: "accepted", want: false},
		{item: invite("tentative", future), name: "tentative", want: false},
		{item: invite("declined", future), name: "declined", want: false},
		{item: cancelled, name: "cancelled", want: false},
		{item: organizer, name: "own event", want: false},
		{item: invite(responseNeedsAction, now.Add(-time.Minute)), name: "ended", want: false},
		{item: invite(responseNeedsAction, now), name: "ends now", want: false},
		{item: noOrganizer, name: "no organizer", want: true},
		{item: otherOffset, name: "other offset not ended", want: true},
		{item: othersOnly, name: "not invited", want: false},
		{item: noAttendees, name: "no attendees", want: false},
		{item: noEnd, name: "no end", want: false},
		{item: allDayToday, name: "all-day today", want: true},
		{item: allDayEnded, name: "all-day ended", want: false},
		{item: noLink, name: "no meeting link", want: false},
		{item: descriptionLink, name: "link in description", want: true},
		{item: conferenceLink, name: "conference entry point", want: true},
	}
	for _, item := range cases {
		self, got := needsAcceptance(item.item, now)
		if got != item.want {
			t.Errorf("%s: needsAcceptance = %t, want %t", item.name, got, item.want)
			continue
		}
		if !got {
			continue
		}
		if self == nil || !self.Self || self.Email != testEmail {
			t.Errorf("%s: attendee = %+v, want self %s", item.name, self, testEmail)
		}
	}
}
