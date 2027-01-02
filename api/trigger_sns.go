package api

import (
	"crypto"
	"crypto/rsa"
	_ "crypto/sha1" // registers SHA1 for crypto.SHA1 (SNS SignatureVersion 1)
	"crypto/sha256" // also registers SHA256 for crypto.SHA256 (SNS SignatureVersion 2)
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/store"
)

// AWS SNS HTTPS-delivery message types (the "Type" field of the JSON envelope).
const (
	snsTypeSubscriptionConfirmation = "SubscriptionConfirmation"
	snsTypeUnsubscribeConfirmation  = "UnsubscribeConfirmation"
	snsTypeNotification             = "Notification"
)

// snsMaxBody caps the pre-auth body read for the SNS receiver. An SNS message is
// at most 256 KiB (the SNS payload limit) plus the JSON envelope; 512 KiB is
// comfortable headroom while still bounding an unauthenticated read (the id in the
// path is non-secret, so this runs before the signature is verified).
const snsMaxBody = 512 << 10

// snsCertMaxBytes bounds the signing-cert fetch: an X.509 PEM is a couple KiB, so
// 16 KiB is generous while capping what an attacker-influenced URL can return.
const snsCertMaxBytes = 16 << 10

// snsCertTTL is how long a fetched signing key keeps answering for the URL it came
// from. The binding is all but immutable: the URL names the certificate, so a
// rotated one arrives under a new URL and the old entry is never asked for
// again, which is why this is hours and not seconds. What it bounds is the one
// thing that does change underneath us: a certificate AWS withdraws goes on
// verifying here until the entry lapses.
const snsCertTTL = time.Hour

// snsCertCacheMax is a sanity bound on the key map. Only a fetch that came back a
// parseable RSA certificate is kept, and an SNS host answers every path it does not
// serve one at with a 29-byte <UnknownOperationException/>, so a caller varying the
// path stores nothing. The cap is here for the day that stops being true, because a
// map fed from a request field and never bounded is how the process OOMs.
const snsCertCacheMax = 64

// The signing-cert fetch budget, spent per source address. A delivery whose
// certificate is already held never asks it, so what this rations is going to the
// network for one we have never seen: for AWS that is a cold process and a
// rotation, for a caller varying the path it is every single request. Keyed on the
// source and nothing else, because a budget keyed on the trigger is one a
// stranger who has read the ARN can empty, and then AWS's own rotation is the
// delivery it refuses.
const (
	snsCertFetchEvery = time.Minute
	snsCertFetchBurst = 3
)

var (
	errSNSBadCertHost  = errors.New("sns signing cert url host is not an amazonaws.com sns host")
	errSNSBadCert      = errors.New("sns signing cert is not a valid rsa certificate")
	errSNSBadSignature = errors.New("sns message signature verification failed")
	errSNSUnknownType  = errors.New("sns message type is not recognized")
	// Refusing to fetch is refusing to verify, and an unverified delivery is one we
	// do not act on, so this joins the other verification failures at the 401.
	errSNSCertFetchRefused = errors.New("sns signing cert fetch budget spent for this source")
	// Every AWS account signs with the same sns.<region>.amazonaws.com certificates, so
	// a signature proves only that some SNS sent this, never that it was the team's.
	// The bound ARN is what supplies that, leaving an unbound trigger firable by anyone
	// who learns its id, and the id is in every list response and receiver URL.
	errSNSUnboundTrigger = errors.New("snsTopicArn is required: without it any AWS account's topic can fire this trigger")
)

// snsGetter performs the two outbound GETs the SNS receiver needs: fetching the
// message signing certificate and confirming a subscription (fetching the
// SubscribeURL). Abstracting it behind an interface is what makes the receiver
// unit-testable with a fake, with no live AWS and no network. Production uses an
// *http.Client, which already satisfies this.
type snsGetter interface {
	Get(url string) (*http.Response, error)
}

// snsGetter returns the injected client for tests or a bounded http.Client in
// production. Kept as a method so the zero-value Server stays valid.
func (s *Server) snsClient() snsGetter {
	if s.SNSHTTPClient != nil {
		return s.SNSHTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// snsMessage is the SNS HTTPS-delivery envelope, covering both the control
// messages (SubscriptionConfirmation / UnsubscribeConfirmation) and Notification.
// Field names match SNS's PascalCase JSON exactly.
type snsMessage struct {
	Type             string `json:"Type"`
	MessageId        string `json:"MessageId"`
	Token            string `json:"Token"`
	TopicArn         string `json:"TopicArn"`
	Subject          string `json:"Subject"`
	Message          string `json:"Message"`
	Timestamp        string `json:"Timestamp"`
	SignatureVersion string `json:"SignatureVersion"`
	Signature        string `json:"Signature"`
	SigningCertURL   string `json:"SigningCertURL"`
	SubscribeURL     string `json:"SubscribeURL"`
	UnsubscribeURL   string `json:"UnsubscribeURL"`
}

// snsHandler is the unauthenticated AWS SNS HTTPS receiver, mounted in
// OuterHandler alongside the webhook receiver so it bypasses the browser
// CSRF + session gates. It authenticates every delivery with the AWS SNS message
// signature (cert-based), then acts on the message type:
//
//   - SubscriptionConfirmation: confirm by GETting the SubscribeURL          -> 200
//   - Notification:             fire the trigger's run, once per message      -> 202
//   - anything else:            ignored                                        -> 204
//
// Response codes: 429 rate limited · 413 oversized · 400 unreadable or non-JSON
// body · 404 unknown or wrong-type id, or a disabled one the sender cannot sign for · 401 topic mismatch · 401 bad
// signature or non-SNS cert host · 502 confirm failed · 503 dispatch failed ·
// 409 a notification to a disabled trigger · 204 a redelivery whose run already went. The id in the path is non-secret;
// authority is a signature over the bound topic.
//
// The per-trigger bucket is not a gate. Every refusal that depends on the
// id spends it through refuseSNS, so a delivery that authenticates never
// asks the bucket and a stranger who has learned an id cannot hold the endpoint
// at 429. The 400s and the 413 answer the same for every id, so there is nothing
// for them to charge for. The three refusals stay three, and the topic compare
// runs ahead of the signature.
//
// The topic compare stops a caller who has only the id. A caller who has the ARN
// too still reaches the signature check, and that is the one step here that leaves
// the server, so snsCertCache holds the keys it has fetched and rations fetching the
// ones it has not, per source address. A certificate it will not fetch is a
// delivery it cannot verify, which is one of the 401s.
func (s *Server) snsHandler() http.HandlerFunc {
	limiter := newWebhookLimiter()
	// Built here, with the limiter, so every request shares one set of signing keys.
	certs := newSNSCertCache()
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		src := s.rateLimitIP(r)

		// Per-source rate limit before any work; refuseSNS spends the per-trigger one.
		if !limiter.byIP.allow(src) {
			writeError(w, http.StatusTooManyRequests, errors.New("rate limited"))
			return
		}

		// (2) Bound the body: read one byte past the cap to detect an oversized
		//     payload instead of silently truncating.
		body, err := io.ReadAll(io.LimitReader(r.Body, snsMaxBody+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("could not read body"))
			return
		}
		if len(body) > snsMaxBody {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("payload too large"))
			return
		}

		// Parsed ahead of the lookup, so a malformed body reads the same for every id.
		var msg snsMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid sns message"))
			return
		}

		// Unscoped lookup: unknown and wrong-type share one 404. A disabled trigger is settled once its sender is known.
		t, err := s.Triggers.GetTriggerByID(id)
		if err != nil || !snsDeliverable(t.Type) {
			refuseSNS(w, limiter, id, http.StatusNotFound, errors.New("not found"))
			return
		}

		// A map read and a string compare, ahead of the fetch below it.
		if want := t.Config["topicArn"]; want == "" || want != msg.TopicArn {
			status, refusal := http.StatusUnauthorized, errors.New("topic mismatch")
			if !t.Enabled {
				status, refusal = http.StatusNotFound, errors.New("not found")
			}
			// Behind the bucket, so a flood of wrong topics costs a bounded number of checks and writes.
			refuseSNS(w, limiter, id, status, refusal, func() {
				// The id alone must not buy an outbound fetch: that takes knowing the bound
				// topic's account, or else the certificate has to be one already held.
				if _, held := certs.lookup(msg.SigningCertURL); !held && !sameTopicAccount(want, msg.TopicArn) {
					return
				}
				if want != "" && verifySNSSignature(msg, s.snsClient(), certs, src) == nil {
					s.recordTriggerEvent(t.ID, store.EventRefused,
						"It came from topic "+clip(msg.TopicArn)+", not this trigger's topic")
				}
			})
			return
		}

		// Verify the SNS signature before anything reads a field off the message.
		if err := verifySNSSignature(msg, s.snsClient(), certs, src); err != nil {
			// A disabled trigger reads like a wrong URL to anyone who cannot sign for its topic.
			if !t.Enabled {
				refuseSNS(w, limiter, id, http.StatusNotFound, errors.New("not found"))
				return
			}
			refuseSNS(w, limiter, id, http.StatusUnauthorized, errors.New("bad signature"))
			return
		}

		switch msg.Type {
		case snsTypeSubscriptionConfirmation:
			// Confirm the subscription by GETting the SubscribeURL. The URL host is
			// validated as an SNS host before the fetch so this cannot be turned into
			// an SSRF against an arbitrary host.
			if err := s.confirmSNSSubscription(msg.SubscribeURL); err != nil {
				s.recordTriggerEvent(t.ID, store.EventRefused, "Couldn't confirm the subscription with AWS")
				writeError(w, http.StatusBadGateway, errors.New("could not confirm subscription"))
				return
			}
			s.recordTriggerEvent(t.ID, store.EventConfirmed, "")
			log.Printf("sns: confirmed subscription for trigger %s topic %s", t.ID, msg.TopicArn)
			w.WriteHeader(http.StatusOK)
		case snsTypeNotification:
			if !t.Enabled {
				s.recordTriggerEvent(t.ID, store.EventRefused, eventTriggerOff)
				writeError(w, http.StatusConflict, errTriggerOff)
				return
			}
			// An s3 trigger fires per matching object in the event, deduplicated.
			if t.Type == store.TriggerTypeS3 {
				s.serveS3Notification(w, t, msg)
				return
			}
			s.serveSNSNotification(w, t, msg)
		default:
			// UnsubscribeConfirmation and anything unrecognized: nothing to do.
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// refuseSNS is every refusal past the trigger id and the only place the
// per-trigger bucket is spent. It sits behind both checks between
// a caller and a run, so a signed delivery from the bound topic never touches the
// bucket, and what the bucket bounds is how fast a caller holding neither is told
// no. Charging at the top of the handler, on an id out of the URL, would let any
// stranger empty the budget and switch off somebody else's endpoint.
//
// The status rides through and is not flattened, because the three
// refusals answer three different questions and none of them fronts a secret
// worth guessing. The charge is what has to stay uniform: all three spend the
// same key at the same point, or the 429 arrives sooner for an id that exists and
// says so.
func refuseSNS(w http.ResponseWriter, limiter *webhookLimiter, id string, status int, err error, charged ...func()) {
	if !limiter.byID.allow(id) {
		writeError(w, http.StatusTooManyRequests, errors.New("rate limited"))
		return
	}
	for _, f := range charged {
		f()
	}
	writeError(w, status, err)
}

// snsDeliverable reports whether a trigger type is served by this receiver. Both
// types arrive as signed SNS deliveries; they differ only in what the message
// body means once the signature has been checked.
func snsDeliverable(triggerType string) bool {
	return triggerType == store.TriggerTypeSNS || triggerType == store.TriggerTypeS3
}

// snsDedupKey names the published message and not the delivery that carried
// it. MessageId is the only identity a bare notification has, and it is one of
// the fields snsStringToSign covers, so a redelivery either repeats the id AWS
// signed or fails verification before it reaches here. Hashing the Message body
// instead would survive redelivery too, but it would fold two separate
// publishes of the same text into one run, which is a worse bug than the one it
// fixes: identical bodies are the normal case for a "go and look" notification.
func snsDedupKey(triggerID, messageID string) string {
	h := sha256.New()
	h.Write([]byte(triggerID))
	h.Write([]byte{0})
	h.Write([]byte(messageID))
	return "sns:" + hex.EncodeToString(h.Sum(nil))
}

// serveSNSNotification fires a bare notification's run, at most once per
// published message.
//
// SNS is at-least-once: a delivery that does not get a timely 200 is sent
// again, and with several API replicas behind one endpoint the retry can land
// on a different one. So every fire claims the message's key before it
// dispatches anything. The claim wins or loses on a primary key in the shared
// store, so exactly one caller gets through; a loser answers 204, which is SNS's
// cue that the delivery landed and the retries can stop. A dispatch that fails
// releases the key and answers 503, so the next delivery still gets its turn.
func (s *Server) serveSNSNotification(w http.ResponseWriter, t store.Trigger, msg snsMessage) {
	key := snsDedupKey(t.ID, msg.MessageId)
	claimed, err := s.claimTriggerEvent(t.OwnerID, key)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("could not dispatch run"))
		return
	}
	// Already fired by an earlier delivery or another replica.
	if !claimed {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// An event path has no caller session, hence the nil actor and team ids.
	runID, err := s.dispatchRun(t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace,
		t.ArgoInstanceID, t.ID, "sns", "", nil, snsNotificationParams(msg), nil, false, nil)
	// No request threaded this far: the peer is AWS, and the trigger id names the binding.
	s.auditDispatch(nil, t.OwnerID, t.WorkflowID, t.ID, "sns", runID, err, nil)
	if err != nil {
		// Nothing ran, so free the key so the next delivery is not swallowed.
		s.releaseTriggerEvent(t.OwnerID, key)
		s.recordTriggerEvent(t.ID, store.EventRefused, err.Error())
		writeError(w, http.StatusServiceUnavailable, errors.New("could not dispatch run"))
		return
	}
	s.completeTriggerEvent(t.OwnerID, key, runID)
	s.recordTriggerEvent(t.ID, store.EventStarted, "1 run")
	writeJSON(w, http.StatusAccepted, map[string]string{"runId": runID})
}

// claimTriggerEvent reserves an event's dedup key, reporting whether this caller
// won it. Shared by both trigger types this receiver serves, so they contend on
// one store rather than two schemes. A nil store means dedup is unconfigured,
// reported as a win so the fire still happens. The v1 run route takes the same
// position by staying unmounted.
func (s *Server) claimTriggerEvent(ownerID, key string) (bool, error) {
	if s.Idempotency == nil {
		return true, nil
	}
	_, won, err := s.Idempotency.ClaimIdempotentWrite(ownerID, key, key, time.Now().Add(store.IdempotentWriteTTL))
	if err != nil {
		return false, err
	}
	return won, nil
}

// completeTriggerEvent records the run a claimed event produced, so the key stays
// held for its TTL and a late redelivery cannot fire a second run.
func (s *Server) completeTriggerEvent(ownerID, key, runID string) {
	if s.Idempotency == nil {
		return
	}
	body, err := json.Marshal(map[string]string{"runId": runID})
	if err != nil {
		return
	}
	if err := s.Idempotency.CompleteIdempotentWrite(ownerID, key, 202, body); err != nil {
		log.Printf("trigger dedup: hold run for %s: %v", key, err)
	}
}

// releaseTriggerEvent drops a claim whose dispatch failed, freeing the event for
// a later delivery to retry.
func (s *Server) releaseTriggerEvent(ownerID, key string) {
	if s.Idempotency == nil {
		return
	}
	if err := s.Idempotency.ReleaseIdempotentWrite(ownerID, key); err != nil {
		log.Printf("trigger dedup: release %s: %v", key, err)
	}
}

// snsNotificationParams turns an SNS Notification into the run's runtime
// parameters, so the workflow can read the delivered payload. Empty fields are
// dropped; nil when nothing is present (keeping a param-free dispatch identical).
func snsNotificationParams(m snsMessage) map[string]string {
	params := map[string]string{}
	if m.Message != "" {
		params["snsMessage"] = m.Message
	}
	if m.MessageId != "" {
		params["snsMessageId"] = m.MessageId
	}
	if m.TopicArn != "" {
		params["snsTopicArn"] = m.TopicArn
	}
	if m.Subject != "" {
		params["snsSubject"] = m.Subject
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// confirmSNSSubscription GETs the SubscribeURL to confirm an SNS subscription.
// The URL is validated as an https SNS host before the fetch, so a forged
// SubscribeURL cannot make the server GET an arbitrary host (SSRF). The response
// body is drained (bounded) and discarded.
func (s *Server) confirmSNSSubscription(subscribeURL string) error {
	u, err := url.Parse(subscribeURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !isSNSHost(u.Hostname()) {
		return errors.New("invalid subscribe url")
	}
	resp, err := s.snsClient().Get(subscribeURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, snsCertMaxBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("subscribe url returned non-2xx")
	}
	return nil
}

// verifySNSSignature verifies an AWS SNS message signature end to end: it
// validates the SigningCertURL host, gets the certificate (from certs, which
// fetches only what it does not already hold and only what src can afford),
// builds the canonical string-to-sign from the signed message fields, and checks
// the RSA signature (SHA1 for SignatureVersion 1, SHA256 for 2). Any failure
// returns a non-nil error, which the handler maps to a 401.
func verifySNSSignature(m snsMessage, get snsGetter, certs *snsCertCache, src string) error {
	// Validate the cert URL host first: only fetch from an SNS cert host over https,
	// so a forged SigningCertURL cannot point us at an attacker-controlled cert (or
	// an arbitrary internal host).
	u, err := url.Parse(m.SigningCertURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !isSNSHost(u.Hostname()) {
		return errSNSBadCertHost
	}

	stringToSign, err := snsStringToSign(m)
	if err != nil {
		return err
	}

	pub, err := certs.publicKey(m.SigningCertURL, src, get)
	if err != nil {
		return err
	}

	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil {
		return errSNSBadSignature
	}

	var hashAlg crypto.Hash
	switch m.SignatureVersion {
	case "1":
		hashAlg = crypto.SHA1
	case "2":
		hashAlg = crypto.SHA256
	default:
		return errSNSBadSignature
	}
	h := hashAlg.New()
	h.Write(stringToSign)
	if err := rsa.VerifyPKCS1v15(pub, hashAlg, h.Sum(nil), sig); err != nil {
		return errSNSBadSignature
	}
	return nil
}

// snsStringToSign builds the canonical bytes SNS signs, per the documented
// scheme: for each signed field, the field name and its value each on their own
// newline-terminated line, in the fixed order SNS specifies. Subject is included
// only when present (Notification). See AWS SNS "Verifying the signatures of
// Amazon SNS messages".
func snsStringToSign(m snsMessage) ([]byte, error) {
	var b strings.Builder
	write := func(k, v string) {
		b.WriteString(k)
		b.WriteByte('\n')
		b.WriteString(v)
		b.WriteByte('\n')
	}
	switch m.Type {
	case snsTypeNotification:
		write("Message", m.Message)
		write("MessageId", m.MessageId)
		if m.Subject != "" {
			write("Subject", m.Subject)
		}
		write("Timestamp", m.Timestamp)
		write("TopicArn", m.TopicArn)
		write("Type", m.Type)
	case snsTypeSubscriptionConfirmation, snsTypeUnsubscribeConfirmation:
		write("Message", m.Message)
		write("MessageId", m.MessageId)
		write("SubscribeURL", m.SubscribeURL)
		write("Timestamp", m.Timestamp)
		write("Token", m.Token)
		write("TopicArn", m.TopicArn)
		write("Type", m.Type)
	default:
		return nil, errSNSUnknownType
	}
	return []byte(b.String()), nil
}

// snsCertEntry is one signing key and the moment it was fetched.
type snsCertEntry struct {
	key       *rsa.PublicKey
	fetchedAt time.Time
}

// snsCertCache holds the signing keys this instance has fetched, and the budget
// that decides whether it is willing to go and get one it does not hold. The two
// belong together: the cache is what makes the budget safe to have, because a
// sender whose certificate is already here never asks for a token, and the budget
// is what makes the cache worth having, because on its own it does nothing about a
// caller who varies the path and misses every time.
//
// Per instance, not per deployment. The key is a URL out of an unauthenticated
// request body, which must not become a row anybody can mint. The cost of that is
// two instances fetching the same handful of AWS certificates separately, which is
// two fetches a day instead of one.
type snsCertCache struct {
	mu    sync.Mutex
	keys  map[string]snsCertEntry
	fetch *keyedLimiter
	now   func() time.Time
}

func newSNSCertCache() *snsCertCache {
	return &snsCertCache{
		keys:  map[string]snsCertEntry{},
		fetch: newKeyedLimiter(rate.Every(snsCertFetchEvery), snsCertFetchBurst, webhookLimiterMax),
		now:   time.Now,
	}
}

// publicKey answers with the signing key for certURL, going to the network only
// when it holds none and src can still afford one. Everything it will not fetch it
// refuses, so the delivery is turned away and not taken on trust.
func (c *snsCertCache) publicKey(certURL, src string, get snsGetter) (*rsa.PublicKey, error) {
	if key, ok := c.lookup(certURL); ok {
		return key, nil
	}
	if !c.fetch.allow(src) {
		return nil, errSNSCertFetchRefused
	}
	key, err := fetchSNSCert(certURL, get)
	if err != nil {
		return nil, err
	}
	c.put(certURL, key)
	return key, nil
}

func (c *snsCertCache) lookup(certURL string) (*rsa.PublicKey, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.keys[certURL]
	if !ok || c.now().Sub(e.fetchedAt) >= snsCertTTL {
		return nil, false
	}
	return e.key, true
}

// put records a fetched key, dropping lapsed entries first and then the lot if that
// still leaves the map full. Emptying it costs a refetch, which is what the budget
// is sized to absorb.
func (c *snsCertCache) put(certURL string, key *rsa.PublicKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for u, e := range c.keys {
		if now.Sub(e.fetchedAt) >= snsCertTTL {
			delete(c.keys, u)
		}
	}
	if len(c.keys) >= snsCertCacheMax {
		c.keys = map[string]snsCertEntry{}
	}
	c.keys[certURL] = snsCertEntry{key: key, fetchedAt: now}
}

// fetchSNSCert fetches a PEM-encoded X.509 certificate from certURL (via the
// injected getter, bounded) and returns its RSA public key. The URL host must
// already have been validated by the caller.
func fetchSNSCert(certURL string, get snsGetter) (*rsa.PublicKey, error) {
	resp, err := get.Get(certURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	pemBytes, err := io.ReadAll(io.LimitReader(resp.Body, snsCertMaxBytes))
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errSNSBadCert
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errSNSBadCert
	}
	return pub, nil
}

// isSNSHost reports whether host is an AWS SNS host, the shape SNS uses for both
// its signing-cert URLs and its SubscribeURLs, e.g. "sns.us-east-1.amazonaws.com".
// It keeps the receiver from fetching an attacker-chosen certificate or being used
// as an SSRF vector.
func isSNSHost(host string) bool {
	return snsHostPattern.MatchString(strings.ToLower(host))
}

// A bare sns. prefix plus an .amazonaws.com suffix also admits sns.s3.amazonaws.com,
// which is virtual-hosted addressing for a bucket named "sns" and is covered by the
// *.s3.amazonaws.com wildcard certificate, so TLS would not stop it. Pinning the
// middle label to a region shape leaves only hosts SNS itself answers on.
var snsHostPattern = regexp.MustCompile(`^sns\.[a-z]{2}(-[a-z]+)+-[0-9]+\.amazonaws\.com$`)
