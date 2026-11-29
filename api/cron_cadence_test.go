package api

import (
	"errors"
	"testing"
	"time"
)

// The install-time gate is only worth as much as the number it reads. The anchor
// is fixed so these counts are arithmetic rather than a function of the day the
// suite happens to run.
func TestProjectedRunsPerMonth(t *testing.T) {
	from := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		specs []string
		want  int
	}{
		{"every five minutes", []string{"*/5 * * * *"}, 8640},
		{"hourly", []string{"0 * * * *"}, 720},
		{"daily descriptor", []string{"@daily"}, 30},
		{"every 90 minutes", []string{"@every 90m"}, 480},
		{"monthly comes round once in the window", []string{"0 0 1 * *"}, 1},
		{"a list is the sum of its schedules", []string{"@daily", "0 * * * *"}, 750},
		{"no schedule commits the cluster to nothing", nil, 0},
		{"a date that never arrives fires never, not always", []string{"0 0 30 2 *"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := projectedRunsPerMonth(c.specs, from)
			if err != nil {
				t.Fatalf("projectedRunsPerMonth: %v", err)
			}
			if got != c.want {
				t.Fatalf("%v projects %d runs a month, want %d", c.specs, got, c.want)
			}
		})
	}
}

// Argo validates a CronWorkflow's schedule with this same parser, so an
// expression we cannot read is one the cluster rejects at admission anyway.
// Saying so at the API beats applying it and leaving the user to find out
// from Argo.
func TestProjectedRunsPerMonthRejectsNonsense(t *testing.T) {
	from := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	for _, spec := range []string{"", "not a cron", "* * * *", "99 * * * *"} {
		if _, err := projectedRunsPerMonth([]string{spec}, from); !errors.Is(err, errBadCronSpec) {
			t.Errorf("%q: err = %v, want errBadCronSpec", spec, err)
		}
	}
}

// The schedule field previews the next runs in the schedule's own timezone.
func TestNextCronFires(t *testing.T) {
	from := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC) // a Thursday

	got, err := nextCronFires("0 9 * * 1-5", "Europe/London", from, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-01-16T09:00:00Z", "2026-01-19T09:00:00Z", "2026-01-20T09:00:00Z"}
	if len(got) != len(want) {
		t.Fatalf("got %d fires, want %d", len(got), len(want))
	}
	for i, at := range got {
		if s := at.UTC().Format(time.RFC3339); s != want[i] {
			t.Errorf("fire %d = %s, want %s", i, s, want[i])
		}
	}

	ny, err := nextCronFires("0 9 * * *", "America/New_York", from, 1)
	if err != nil || ny[0].UTC().Hour() != 14 {
		t.Errorf("New York 09:00 = %v (%v), want 14:00 UTC", ny, err)
	}

	if _, err := nextCronFires("0 9 * *", "", from, 3); !errors.Is(err, errBadCronSpec) {
		t.Errorf("four fields: err = %v, want errBadCronSpec", err)
	}
	if _, err := nextCronFires("0 9 * * *", "Mars/Olympus", from, 3); !errors.Is(err, errBadTimezone) {
		t.Errorf("unknown zone: err = %v, want errBadTimezone", err)
	}
	if got, err := nextCronFires("0 0 30 2 *", "", from, 3); err != nil || len(got) != 0 {
		t.Errorf("30 February: got %v, %v, want no fires", got, err)
	}
}
