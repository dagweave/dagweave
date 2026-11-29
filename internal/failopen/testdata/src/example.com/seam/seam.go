package seam

import "context"

// UserStore reads across an I/O boundary, so its calls take a context, which is how
// the handler pass tells a read that can outage from a pure lookup that cannot.
type UserStore interface {
	User(ctx context.Context, id string) (User, error)
}

type User struct{ Email string }

type TeamStore interface {
	Membership(team, user string) (Member, error)
	Team(id string) (Team, error)
}

type RunStore interface {
	Count(owner string) (int, error)
}

type Member struct{ Role string }

type Team struct{ Scoping string }

type Config struct{ Name string }

type Template struct{ Suspend *SuspendSpec }

type SuspendSpec struct{ Duration string }

// Schedule is what a parse hands back: an interface that reads nothing.
type Schedule interface{ Next() }

// Parse checks a spec and reads nothing, the shape of cron.ParseStandard.
func Parse(spec string) (Schedule, error) { return nil, nil }
