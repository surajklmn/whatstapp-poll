package main

import (
	"database/sql"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
)

func TestParseCloseTime(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    *clockTime
		wantErr bool
	}{
		{name: "24h 10:00", input: "10:00", want: &clockTime{Hour: 10, Minute: 0, Second: 0}},
		{name: "24h with seconds", input: "10:15:30", want: &clockTime{Hour: 10, Minute: 15, Second: 30}},
		{name: "12h uppercase", input: "10:00 AM", want: &clockTime{Hour: 10, Minute: 0, Second: 0}},
		{name: "12h lowercase no space", input: "10am", want: &clockTime{Hour: 10, Minute: 0, Second: 0}},
		{name: "disabled none", input: "none", want: nil},
		{name: "disabled off", input: "OFF", want: nil},
		{name: "disabled empty", input: "   ", want: nil},
		{name: "invalid", input: "25:99", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCloseTime(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseCloseTime(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if (got == nil) != (tc.want == nil) {
				t.Fatalf("parseCloseTime(%q) = %+v, want %+v", tc.input, got, tc.want)
			}
			if got != nil && *got != *tc.want {
				t.Fatalf("parseCloseTime(%q) = %+v, want %+v", tc.input, *got, *tc.want)
			}
		})
	}
}

func TestParsePollDuration(t *testing.T) {
	if d, err := parsePollDuration("2h"); err != nil || d != 2*time.Hour {
		t.Fatalf("got (%v, %v), want (2h, nil)", d, err)
	}
	for _, disabled := range []string{"", "none", "OFF"} {
		if d, err := parsePollDuration(disabled); err != nil || d != 0 {
			t.Fatalf("parsePollDuration(%q) = (%v, %v), want (0, nil)", disabled, d, err)
		}
	}
	for _, invalid := range []string{"0s", "-1h", "abc"} {
		if _, err := parsePollDuration(invalid); err == nil {
			t.Fatalf("expected error for %q", invalid)
		}
	}
}

func TestComputePollEndTime(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Kathmandu")
	if err != nil {
		t.Fatalf("failed to load Asia/Kathmandu: %v", err)
	}
	closeAt := &clockTime{Hour: 10, Minute: 0, Second: 0}

	t.Run("before 10am uses same day", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 7, 0, 0, 0, loc)
		got := computePollEndTime(now, closeAt, 0, loc)
		want := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)
		if got == nil || !got.Equal(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("at or after 10am rolls to next day", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)
		got := computePollEndTime(now, closeAt, 0, loc)
		want := time.Date(2026, 12, 3, 10, 0, 0, 0, loc)
		if got == nil || !got.Equal(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("duration overrides closeTime", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 8, 0, 0, 0, loc)
		got := computePollEndTime(now, closeAt, 2*time.Hour, loc)
		want := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)
		if got == nil || !got.Equal(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("nil closeTime and zero duration returns nil", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 7, 0, 0, 0, loc)
		if got := computePollEndTime(now, nil, 0, loc); got != nil {
			t.Fatalf("got %v, want nil", got)
		}
	})
}

func TestBuildPollMessage(t *testing.T) {
	client := &whatsmeow.Client{}
	loc := time.FixedZone("NPT", 5*3600+45*60)
	end := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)

	withEnd := buildPollMessage(client, "Food today?", []string{"Yes", "No"}, 1, &end)
	if withEnd.PollCreationMessage == nil {
		t.Fatal("expected PollCreationMessage to be non-nil")
	}
	if withEnd.PollCreationMessage.EndTime == nil || *withEnd.PollCreationMessage.EndTime != end.UnixMilli() {
		t.Fatalf("got EndTime %v, want %d", withEnd.PollCreationMessage.EndTime, end.UnixMilli())
	}

	withoutEnd := buildPollMessage(client, "Food today?", []string{"Yes", "No"}, 1, nil)
	if withoutEnd.PollCreationMessage == nil {
		t.Fatal("expected PollCreationMessage to be non-nil")
	}
	if withoutEnd.PollCreationMessage.EndTime != nil {
		t.Fatalf("expected nil EndTime, got %v", *withoutEnd.PollCreationMessage.EndTime)
	}
}

func TestResolveClosedMessage(t *testing.T) {
	if got := resolveClosedMessage("  Poll closed  "); got != "Poll closed" {
		t.Fatalf("got %q, want %q", got, "Poll closed")
	}
	for _, disabled := range []string{"", "none", "OFF", "disabled"} {
		if got := resolveClosedMessage(disabled); got != "" {
			t.Fatalf("resolveClosedMessage(%q) = %q, want empty", disabled, got)
		}
	}
}

func TestPendingPollCloseStore(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory sqlite: %v", err)
	}
	defer db.Close()

	if err := initPollCloseTable(db); err != nil {
		t.Fatalf("initPollCloseTable failed: %v", err)
	}

	now := time.Unix(1700000000, 0)
	expired := now.Add(-1 * time.Minute)
	upcoming := now.Add(3 * time.Hour)

	if err := savePendingPollClose(db, "old-poll", "123@g.us", expired); err != nil {
		t.Fatalf("save expired failed: %v", err)
	}
	if err := savePendingPollClose(db, "new-poll", "123@g.us", upcoming); err != nil {
		t.Fatalf("save upcoming failed: %v", err)
	}

	pending, err := loadPendingPollCloses(db, now)
	if err != nil {
		t.Fatalf("loadPendingPollCloses failed: %v", err)
	}
	if len(pending) != 1 || pending[0].PollID != "new-poll" || pending[0].ChatJID != "123@g.us" || pending[0].CloseAt.Unix() != upcoming.Unix() {
		t.Fatalf("unexpected pending closes: %+v", pending)
	}

	if err := deletePendingPollClose(db, "new-poll"); err != nil {
		t.Fatalf("deletePendingPollClose failed: %v", err)
	}
	pending, err = loadPendingPollCloses(db, now)
	if err != nil {
		t.Fatalf("loadPendingPollCloses after delete failed: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending closes after delete, got %+v", pending)
	}
}

func TestSplitOptionsDefault(t *testing.T) {
	got := splitOptions("  ,  ")
	if len(got) != 2 || got[0] != "Veg" || got[1] != "Non-Veg" {
		t.Fatalf("got %v, want [Veg Non-Veg]", got)
	}
}
