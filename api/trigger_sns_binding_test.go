// An SNS signature only proves that some AWS account's SNS signed the message:
// every account signs with the same sns.<region>.amazonaws.com certificates. The
// topic ARN is the only thing tying a delivery to the owner whose trigger id is
// in the path, and that id travels in URLs, logs and screenshots. Both dispatch
// tests here use two topics for that reason: one bound, one belonging to someone else.
package api

import (
	"net/http"
	"testing"
)

const (
	ownTopic     = "arn:aws:sns:us-east-1:111111111111:mine"
	foreignTopic = "arn:aws:sns:us-east-1:999999999999:attacker"
)

// TestSNSForeignTopicRefused: a signature-valid notification published from an
// attacker's own topic must not fire a trigger bound to a different one.
func TestSNSForeignTopicRefused(t *testing.T) {
	key, certPEM := testRSACert(t)
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, map[string]string{"topicArn": ownTopic})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	m := snsNotification(t, key, "foreign-1", `{"k":"v"}`)
	m.TopicArn = foreignTopic
	m = signSNS(t, key, m)
	if code := postSNS(t, url, m); code == http.StatusAccepted {
		t.Errorf("foreign topic accepted, want a refusal")
	}
	if n := runCount(t, st); n != 0 {
		t.Errorf("foreign topic dispatched %d runs, want 0", n)
	}

	own := snsNotification(t, key, "own-1", `{"k":"v"}`)
	own.TopicArn = ownTopic
	own = signSNS(t, key, own)
	if code := postSNS(t, url, own); code != http.StatusAccepted {
		t.Fatalf("bound topic = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("bound topic dispatched %d runs, want 1", n)
	}
}

// TestSNSUnboundTriggerRefused: with no topic ARN a trigger accepts a
// signature-valid message from any AWS account, so anyone who learns the 64-bit
// trigger id can run the owner's workflow with parameters of their choosing.
func TestSNSUnboundTriggerRefused(t *testing.T) {
	key, certPEM := testRSACert(t)
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, nil)
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	m := snsNotification(t, key, "unbound-1", `{"k":"v"}`)
	m.TopicArn = foreignTopic
	m = signSNS(t, key, m)
	if code := postSNS(t, url, m); code == http.StatusAccepted {
		t.Errorf("unbound trigger accepted a stranger's topic, want a refusal")
	}
	if n := runCount(t, st); n != 0 {
		t.Errorf("unbound trigger dispatched %d runs, want 0", n)
	}
}

// TestIsSNSHostRejectsWildcardCoveredHosts: the check decides whose certificate
// a signature may be verified against, so anything another AWS service could
// serve has to fail it.
func TestIsSNSHostRejectsWildcardCoveredHosts(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"sns.us-east-1.amazonaws.com", true},
		{"SNS.EU-WEST-2.AMAZONAWS.COM", true},
		{"sns.us-gov-west-1.amazonaws.com", true},
		{"sns.ap-southeast-3.amazonaws.com", true},
		// A bucket named "sns" is served under the *.s3.amazonaws.com cert.
		{"sns.s3.amazonaws.com", false},
		{"sns.evil.us-east-1.amazonaws.com", false},
		{"sns..amazonaws.com", false},
		{"sns.cloudfront.amazonaws.com", false},
		{"notsns.us-east-1.amazonaws.com", false},
		{"sns.us-east-1.amazonaws.com.evil.test", false},
	} {
		if got := isSNSHost(tc.host); got != tc.want {
			t.Errorf("isSNSHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

// TestCreateSNSTriggerRequiresTopicARN: the receiver refuses an unbound trigger,
// so create must not mint one that can never fire.
func TestCreateSNSTriggerRequiresTopicARN(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)

	for _, body := range []string{
		`{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"sns","enabled":true}`,
		`{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"s3","enabled":true,"s3Bucket":"landing"}`,
	} {
		postJSON(t, srv.URL+"/api/triggers", []byte(body), http.StatusBadRequest, nil)
	}

	ok := `{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"sns","enabled":true,"snsTopicArn":"` + ownTopic + `"}`
	postJSON(t, srv.URL+"/api/triggers", []byte(ok), http.StatusOK, nil)
}
