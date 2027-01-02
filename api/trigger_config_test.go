package api

import (
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

func TestTriggerSourceValuesThatCannotMatchAreRefused(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	const topic = "arn:aws:sns:us-east-1:123456789012:uploads"
	base := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","type":"s3",`
	create := func(bucket, arn string) (int, string) {
		return request(t, http.MethodPost, srv.URL+"/api/triggers", base+`"s3Bucket":"`+bucket+`","snsTopicArn":"`+arn+`"}`)
	}
	for _, b := range []string{"s3://lake/", "lake/in", "my lake", "arn:aws:s3:::lake", "ab", strings.Repeat("a", 256)} {
		if code, body := create(b, topic); code != http.StatusBadRequest || !strings.Contains(body, "s3Bucket") {
			t.Errorf("bucket %q = %d %s", b, code, body)
		}
	}
	for _, a := range []string{"uploads", "arn:aws:sqs:us-east-1:123456789012:q", "arn:aws:sns:us-east-1:1:t",
		topic + "/x", topic + ":0f1e"} {
		if code, body := create("lake", a); code != http.StatusBadRequest || !strings.Contains(body, "snsTopicArn") {
			t.Errorf("topic %q = %d %s", a, code, body)
		}
	}
	if code, body := create("lake", topic+".fifo"); code != http.StatusBadRequest || !strings.Contains(body, "FIFO") {
		t.Errorf("fifo = %d %s", code, body)
	}
	for _, ok := range [][2]string{{"My_Legacy.Bucket", topic}, {strings.Repeat("a", 255), "arn:aws-us-gov:sns:us-gov-west-1:123456789012:t"},
		{"abc", "arn:aws-cn:sns:cn-north-1:123456789012:A_b-1"}} {
		if code, body := create(ok[0], ok[1]); code != http.StatusOK {
			t.Errorf("%v = %d %s", ok, code, body)
		}
	}

	var made map[string]any
	postJSON(t, srv.URL+"/api/triggers", []byte(base+`"enabled":true,"s3Bucket":"lake","s3Prefix":"/in","s3Suffix":"*.csv","snsTopicArn":"`+topic+`"}`), http.StatusOK, &made)
	id := made["id"].(string)
	if made["enabled"] != true {
		t.Fatalf("enabled = %v", made["enabled"])
	}
	url := srv.URL + "/api/triggers/" + id
	update := func(extra string) (int, string) {
		return request(t, http.MethodPut, url, `{"namespace":"argo","enabled":true`+extra+`}`)
	}
	config := func() map[string]string {
		tr, err := st.GetTriggerByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return tr.Config
	}
	if err := st.RecordTriggerEvent(id, time.Now(), store.EventIgnored, "old settings"); err != nil {
		t.Fatal(err)
	}
	recorded := func() bool {
		tr, _ := st.GetTriggerByID(id)
		return tr.LastEventAt != nil && tr.LastEventDetail != ""
	}
	want := map[string]string{"bucket": "lake", "prefix": "/in", "suffix": "*.csv", "topicArn": topic}
	if code, body := update(""); code != http.StatusOK || !maps.Equal(config(), want) {
		t.Fatalf("omitted fields = %d %s %v", code, body, config())
	}
	if !recorded() {
		t.Fatal("an edit that left the settings alone dropped the last event")
	}
	for _, bad := range []string{`,"s3Bucket":""`, `,"s3Bucket":"s3://x"`, `,"snsTopicArn":""`, `,"snsTopicArn":"nope"`} {
		if code, _ := update(bad); code != http.StatusBadRequest || !maps.Equal(config(), want) {
			t.Errorf("update %s = %d, config %v", bad, code, config())
		}
	}
	if code, body := update(`,"s3Prefix":"","s3Bucket":"lake2"`); code != http.StatusOK {
		t.Fatalf("update = %d %s", code, body)
	}
	if recorded() {
		t.Fatal("the last event outlived the settings it was about")
	}
	want = map[string]string{"bucket": "lake2", "suffix": "*.csv", "topicArn": topic}
	if !maps.Equal(config(), want) {
		t.Fatalf("config = %v, want %v", config(), want)
	}
	if code, body := update(`,"s3Prefix":" my files /","s3Bucket":" lake2 "`); code != http.StatusOK ||
		config()["prefix"] != " my files /" || config()["bucket"] != "lake2" {
		t.Fatalf("spaces in a prefix are part of it: %d %s %v", code, body, config())
	}

	// A value saved before the check can be sent back unchanged, so the trigger can be switched off.
	tr, _ := st.GetTriggerByID(id)
	tr.Config = map[string]string{"bucket": "s3://old/", "topicArn": "old"}
	if err := st.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if code, body := request(t, http.MethodPut, url, `{"namespace":"argo","enabled":false,"s3Bucket":"s3://old/","snsTopicArn":"old"}`); code != http.StatusOK {
		t.Fatalf("turning off an old bad trigger = %d %s", code, body)
	}

	var cron map[string]any
	postJSON(t, srv.URL+"/api/triggers", []byte(`{"workflowId":"`+wfID+`","connectorId":"`+connID+`","namespace":"argo","type":"manual"}`), http.StatusOK, &cron)
	for _, f := range []string{`,"s3Bucket":"lake"`, `,"snsTopicArn":"` + topic + `"`} {
		code, body := request(t, http.MethodPut, srv.URL+"/api/triggers/"+cron["id"].(string), `{"namespace":"argo","enabled":false`+f+`}`)
		if code != http.StatusBadRequest {
			t.Errorf("manual trigger given %s = %d %s", f, code, body)
		}
	}
}

func request(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(got)
}
