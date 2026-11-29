// A file that reached the cluster's object store before the run did. It goes up
// on a route of its own, so dagweave never holds the bytes and cannot be asked
// for them again: what comes back is a signature over where the connector put
// them, and the run request carries that instead of the file. The signature is
// what stops a caller who may run a workflow but not edit one from pointing a run
// at any object in the user's bucket, which authoring an artifact source
// already lets a caller with workflow:write do.
package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// maxHandleUploadBytes is the connector's own MaxUploadBytes restated, not a
// limit of ours: connect-go throws an over-large message away whole instead of
// truncating it, and the transport error it raises names no file, no size
// and no limit. Refusing here makes that a 400 naming the file.
const maxHandleUploadBytes = 3 << 20

// inputHandleTTL bounds the gap between choosing a file and pressing Run, and
// nothing longer: the run request exchanges the handle for a bucket and key on
// the row, so a run that then waits in the queue for an hour is unaffected.
const inputHandleTTL = time.Hour

// errInputHandle is the one refusal every bad handle wears. It says nothing about
// which check failed, because a caller guessing at signatures learns as much from
// "expired" as from "not signed" and a caller holding a real one sees neither.
var errInputHandle = errors.New(
	"One of this run's attached files couldn't be used. Attach it again and run the workflow.")

// errHandleWithRanking is what a ranked run carrying a handle gets. It is a
// refusal and not a silent collapse because the run picker is where somebody
// chose the ranking.
var errHandleWithRanking = errors.New(
	"This run's files are already on one cluster, so it can't rank clusters. Run it on that cluster instead.")

// errRerunStoredFiles is the 409 a re-run of a handle-backed run gets. It names the
// artifacts because whoever presses re-run has to go and find those files
// again, so the message has to say which. Re-referencing a key
// dagweave holds no credential to check still exists is not an option.
func errRerunStoredFiles(names []string) error {
	them := "the files"
	if len(names) == 1 {
		them = "the file"
	}
	return fmt.Errorf("Dagweave didn't keep a copy of %s, so this run can't be started again. Open the workflow, attach %s again and run it.",
		strings.Join(names, ", "), them)
}

// checkRerunnableFiles refuses a re-run whose files dagweave never held.
func checkRerunnableFiles(files map[string]runFile) error {
	var stored []string
	for _, name := range sortedKeys(files) {
		if files[name].stored() {
			stored = append(stored, name)
		}
	}
	if len(stored) == 0 {
		return nil
	}
	return errRerunStoredFiles(stored)
}

// inputHandle is what a signature covers. The owner, workflow, connector and argo
// instance are all in it because each is a way of using somebody else's object:
// another team's, another workflow's, or one in a bucket the cluster this run
// lands on cannot read. Short json names because this rides in a request body.
type inputHandle struct {
	Bucket         string `json:"b"`
	Key            string `json:"k"`
	Filename       string `json:"f"`
	OwnerID        string `json:"o"`
	WorkflowID     string `json:"w"`
	ConnectorID    string `json:"c"`
	ArgoInstanceID string `json:"i"`
	ExpiresAt      int64  `json:"x"`
}

// mintInputHandle signs one upload. The payload travels in the clear: it names an
// object the caller just put there, so there is nothing in it they did not supply.
func mintInputHandle(secret string, h inputHandle) (string, error) {
	payload, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	return body + "." + signInputHandle(secret, body), nil
}

// verifyInputHandle answers what a presented handle turns out to name, or
// errInputHandle. The signature is checked before the payload is parsed, so a
// forged body is never unmarshalled.
func verifyInputHandle(secret, token string, now time.Time) (inputHandle, error) {
	body, mac, ok := strings.Cut(token, ".")
	if !ok {
		return inputHandle{}, errInputHandle
	}
	if !hmac.Equal([]byte(mac), []byte(signInputHandle(secret, body))) {
		return inputHandle{}, errInputHandle
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return inputHandle{}, errInputHandle
	}
	var h inputHandle
	if err := json.Unmarshal(payload, &h); err != nil {
		return inputHandle{}, errInputHandle
	}
	if now.After(time.Unix(h.ExpiresAt, 0)) {
		return inputHandle{}, errInputHandle
	}
	return h, nil
}

// signInputHandle is the HMAC both ends use. Callers hold an empty secret out:
// hmac.New takes a zero-length key, so an unset one would verify anything.
// errRunUploadUnsigned is what the mount logs when RUN_UPLOAD_SECRET is unset.
// The value is an HMAC key and nothing else, so any random string sets it; it
// just has to be the same on every replica, because a handle minted by one is
// presented to whichever the load balancer picks next.
var errRunUploadUnsigned = errors.New(
	"RUN_UPLOAD_SECRET is unset, so POST /api/workflows/{id}/inputs stays unmounted and every attached " +
		"file takes the inline path: 512 KiB across ALL files on a run rather than 3 MiB each")

func signInputHandle(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// addInputHandles folds the run request's handles into the files the run carries,
// after checking each one names an object this caller put there for this workflow
// and this cluster. What comes back has no bytes on it: the upload column keeps
// the bucket and key, which is all dispatch needs and all a later read can get.
func (s *Server) addInputHandles(
	files map[string]runFile, handles map[string]string,
	owner, workflowID, connectorID, argoInstanceID string, ranked bool,
) (map[string]runFile, error) {
	if len(handles) == 0 {
		return files, nil
	}
	if s.RunUploadSecret == "" {
		return nil, errInputHandle
	}
	if ranked {
		return nil, errHandleWithRanking
	}
	out := make(map[string]runFile, len(files)+len(handles))
	for name, f := range files {
		out[name] = f
	}
	now := time.Now()
	for name, token := range handles {
		if _, clash := out[name]; clash {
			return nil, fmt.Errorf("%q has two files attached. Attach just one and try again.", name)
		}
		h, err := verifyInputHandle(s.RunUploadSecret, token, now)
		if err != nil {
			return nil, err
		}
		if h.OwnerID != owner || h.WorkflowID != workflowID || h.ConnectorID != connectorID || h.ArgoInstanceID != argoInstanceID {
			return nil, errInputHandle
		}
		out[name] = runFile{Filename: h.Filename, Bucket: h.Bucket, Key: h.Key}
	}
	// The count cap is the run's, so it has to be re-asked once the handles are in it.
	if len(out) > maxInputArtifacts {
		return nil, fmt.Errorf("A run takes up to %d files, and this one has %d. Remove some and try again.",
			maxInputArtifacts, len(out))
	}
	return out, nil
}
