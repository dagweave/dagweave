// A presigned artifact URL expires on a clock dagweave does not own. The connector
// signs one for an hour at status-report time (DefaultTTL in its
// internal/artifacts/resolver.go) and signs again only when its stream
// reconnects while the Workflow is still in the cluster, so a link on
// yesterday's run is an S3 error page waiting for a click. Nothing here can sign
// a replacement: the read credentials are the user's. What a SigV4 URL does
// carry is its own expiry, which is enough to stop serving links known to be
// dead.
package api

import (
	"net/url"
	"strconv"
	"time"

	"github.com/dagweave/dagweave/store"
)

// The layout SigV4 stamps into X-Amz-Date (minio-go's iso8601DateFormat).
const sigV4DateLayout = "20060102T150405Z"

// presignExpiry reads when a presigned URL's signature runs out, from the
// X-Amz-Date and X-Amz-Expires it carries in the clear. False for anything it
// cannot read, so a URL of a shape we do not recognise is left alone and not
// declared dead on a guess.
func presignExpiry(raw string) (time.Time, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return time.Time{}, false
	}
	q := u.Query()
	signed, err := time.Parse(sigV4DateLayout, q.Get("X-Amz-Date"))
	if err != nil {
		return time.Time{}, false
	}
	secs, err := strconv.Atoi(q.Get("X-Amz-Expires"))
	if err != nil {
		return time.Time{}, false
	}
	return signed.Add(time.Duration(secs) * time.Second), true
}

// The serving cluster's verdict on features.artifacts, as the run detail carries
// it. Empty is a third state: the connector reported no toggle of that name, and
// silence is not "off" (see store.ServedInstance.Features).
const (
	artifactsServing    = "enabled"
	artifactsNotServing = "disabled"
)

// runArtifactsState reads features.artifacts off the instance serving this run,
// so a run whose artifacts carry no URL can say the cluster is not signing them
// and not look like a presign that failed. Empty for an
// instance that reported no such toggle and for a run matching no instance.
func runArtifactsState(conn store.Connector, run store.Run) string {
	for _, si := range conn.ServedInstances {
		if si.ArgoInstanceID != run.ArgoInstanceID || si.Namespace != run.ArgoNamespace {
			continue
		}
		for _, f := range si.Features {
			if f.Name != "artifacts" {
				continue
			}
			if f.Enabled {
				return artifactsServing
			}
			return artifactsNotServing
		}
		return ""
	}
	return ""
}

// dropExpiredArtifactURLs takes back every artifact URL whose signature has
// already run out and marks it, so the run detail can say the link is gone
// instead of sending a reader to an AccessDenied page. Bucket and key stay:
// they are the part of the ref that does not expire.
func dropExpiredArtifactURLs(arts []runArtifact, now time.Time) {
	for i := range arts {
		if arts[i].URL == "" {
			continue
		}
		exp, ok := presignExpiry(arts[i].URL)
		if !ok || now.Before(exp) {
			continue
		}
		arts[i].URL = ""
		arts[i].URLExpired = true
	}
}
