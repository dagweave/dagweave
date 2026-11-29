// Fetching the signing certificate is the only pre-credential step in the SNS receiver that makes an
// outbound request. The topic compare sits in front of it and stops a caller holding only a trigger id;
// these tests cover the caller who has read the bound ARN as well. Every flood below names the bound
// topic and varies the SigningCertURL, because a message refused before the fetch says nothing about
// the fetch.

package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// certURLFor is a signing-cert URL shaped like the ones AWS serves, differing only in the part a
// sender chooses. The host check pins the host and nothing pins the path, so every distinct path
// names a certificate the receiver has never held.
func certURLFor(n int) string {
	return fmt.Sprintf("https://sns.us-east-1.amazonaws.com/SimpleNotificationService-%032x.pem", n)
}

// rotatedCertURL is where AWS's next signing certificate turns up. Only that nobody has fetched it
// yet marks it out, so an allowlist of known URLs cannot survive a rotation.
const rotatedCertURL = "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-rotated.pem"

// boundTopicMessage is what a caller holding BOTH the trigger id and the ARN can
// put together: the topic compare passes, so the certificate fetch is the next
// thing between them and a run. The signature is junk, because they cannot make a
// real one, but everything the receiver reads before the fetch is well formed.
func boundTopicMessage(n int) snsMessage {
	return snsMessage{
		Type:             snsTypeNotification,
		MessageId:        fmt.Sprintf("known-arn-%d", n),
		TopicArn:         snsLockoutTopic,
		Message:          "hi",
		Timestamp:        "2026-07-20T00:00:00.000Z",
		SignatureVersion: "1",
		SigningCertURL:   certURLFor(n),
		Signature:        base64.StdEncoding.EncodeToString([]byte("not a signature")),
	}
}

// rotatedDelivery is the first real delivery signed by AWS's new certificate, served
// at a URL the receiver has never fetched.
func rotatedDelivery(t *testing.T, f *snsLockoutFixture, messageID string) snsMessage {
	t.Helper()
	key, pemBytes := testRSACert(t)
	f.getter.certByURL = map[string][]byte{rotatedCertURL: pemBytes}
	return signSNS(t, key, snsMessage{
		Type:           snsTypeNotification,
		MessageId:      messageID,
		TopicArn:       snsLockoutTopic,
		Message:        `{"order":"A-2"}`,
		Timestamp:      "2026-07-20T00:00:00.000Z",
		SigningCertURL: rotatedCertURL,
	})
}

// Knowing the ARN gets a caller past the compare, and every request they send names a certificate
// we do not hold, so without a budget on the fetch each one is an outbound HTTPS GET. The loop runs
// to webhookBurst because that is every request one address lands before byIP answers 429.
func TestSNSKnownArnCannotForceACertificateFetchPerRequest(t *testing.T) {
	f := newSNSLockoutFixture(t)

	attempts := webhookBurst
	for i := 0; i < attempts; i++ {
		if code := snsFrom(f, f.tid, boundTopicMessage(i), 113, 7); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401; a caller who cannot produce a signature must be "+
				"refused, whether or not we were willing to fetch a certificate for them", i, code)
		}
	}
	if n := len(f.getter.certFetches); n != snsCertFetchBurst {
		t.Fatalf("%d deliveries naming the bound topic, each with a signing-cert URL this box has "+
			"never held, pulled the certificate %d times, want %d; knowing an id and its ARN must "+
			"not buy an outbound request per attempt", attempts, n, snsCertFetchBurst)
	}
}

// A real sender's certificate is fetched once and reused, and when AWS rotates to a new one the
// receiver learns it instead of refusing everything.
func TestSNSCertificateIsFetchedOnceAndSurvivesRotation(t *testing.T) {
	f := newSNSLockoutFixture(t)

	for _, id := range []string{"live-1", "live-2", "live-3"} {
		if code := snsFrom(f, f.tid, realDelivery(t, f, id), 114, 9); code != http.StatusAccepted {
			t.Fatalf("bound-topic delivery %s = %d, want 202", id, code)
		}
	}
	if n := len(f.getter.certFetches); n != 1 {
		t.Fatalf("three deliveries signed by one certificate fetched it %d times, want 1; the key "+
			"behind a URL does not change, so asking AWS again per delivery is the whole cost", n)
	}

	if code := snsFrom(f, f.tid, rotatedDelivery(t, f, "after-rotation"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("the first delivery signed by a rotated certificate = %d, want 202; a receiver that "+
			"cannot learn a signing key it has not seen turns every AWS rotation into an outage", code)
	}
	if n := runCount(t, f.st); n != 4 {
		t.Fatalf("four distinct deliveries dispatched %d runs, want 4", n)
	}
}

// What the budget is keyed on. A stranger who has read the ARN can empty whatever they can reach;
// it must not be the thing AWS needs when its certificate changes.
func TestSNSCertBudgetSpentByAStrangerDoesNotBlockARotation(t *testing.T) {
	f := newSNSLockoutFixture(t)

	if code := snsFrom(f, f.tid, realDelivery(t, f, "before-rotation"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("bound-topic delivery = %d, want 202", code)
	}

	// The caller from the test above, spending everything their own address allows.
	for i := 0; i < webhookBurst; i++ {
		snsFrom(f, f.tid, boundTopicMessage(i), 113, 7)
	}
	spent := len(f.getter.certFetches) - 1

	if code := snsFrom(f, f.tid, rotatedDelivery(t, f, "mid-attack-rotation"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("a rotated certificate's first delivery = %d, want 202, after a stranger spent the "+
			"fetch budget on %d certificates of their own; a budget somebody who has read the ARN "+
			"can empty must not stand between AWS and a run", code, spent)
	}
}

// How long a key is held. Held for the life of the process, it would be a key AWS cannot take back.
func TestSNSCertCacheStopsTrustingAKeyItHasHeldTooLong(t *testing.T) {
	_, certPEM := testRSACert(t)
	getter := &fakeSNSGetter{certPEM: certPEM}
	c := newSNSCertCache()
	now := time.Now()
	c.now = func() time.Time { return now }

	url := "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-abc.pem"
	for i := 0; i < 2; i++ {
		if _, err := c.publicKey(url, "203.0.113.1", getter); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if n := len(getter.certFetches); n != 1 {
		t.Fatalf("two lookups inside the %s hold time fetched %d times, want 1", snsCertTTL, n)
	}

	now = now.Add(snsCertTTL + time.Second)
	if _, err := c.publicKey(url, "203.0.113.1", getter); err != nil {
		t.Fatalf("lookup past the hold time: %v", err)
	}
	if n := len(getter.certFetches); n != 2 {
		t.Fatalf("a lookup past the %s hold time left the fetch count at %d, want 2; a signing key "+
			"kept for as long as the process lives is one AWS has no way to withdraw", snsCertTTL, n)
	}
}
