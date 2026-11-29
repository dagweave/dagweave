// A run's artifacts and attached files over the public API. The list mints the
// same short-lived link the run view's View button does, behind the same gates.
// The content read goes through the connector like the in-app viewer, up to the
// viewer's size cap, and comes back as JSON and not as bytes to render,
// because the app's origin never serves an artifact as its own type.

package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// v1RunArtifact is one artifact, with a link that opens it when one could be minted.
type v1RunArtifact struct {
	runArtifact
	DownloadURL       string     `json:"downloadUrl,omitempty"`
	DownloadExpiresAt *time.Time `json:"downloadExpiresAt,omitempty"`
}

var errArtifactsNotServed = errors.New("this run's cluster can't send artifacts back until its Dagweave connector is upgraded")

// v1ListRunArtifacts is the run view's artifact list, with a download link on each.
func (s *Server) v1ListRunArtifacts(w http.ResponseWriter, r *http.Request) {
	run, err := s.artifactRun(w, r)
	if err != nil {
		return
	}
	var arts []runArtifact
	if len(run.Artifacts) > 0 {
		if err := json.Unmarshal(run.Artifacts, &arts); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	dropExpiredArtifactURLs(arts, time.Now())
	mint := s.artifactOriginUsable() && s.ArtifactTokens != nil
	if s.Dispatcher != nil {
		if serves, known := s.Dispatcher.ServesArtifactBytes(run.ConnectorID); known && !serves {
			mint = false
		}
	}
	out := make([]v1RunArtifact, 0, len(arts))
	for _, a := range arts {
		v := v1RunArtifact{runArtifact: a}
		if mint && a.Bucket != "" && a.Key != "" {
			expires := time.Now().Add(store.ArtifactTokenTTL)
			token, err := s.ArtifactTokens.MintArtifactToken(run.OwnerID, run.ID, a.Bucket, a.Key, expires)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			s.recordAudit(r, run.OwnerID, auditActionArtifactToken, store.AuditOutcomeSuccess, "run", run.ID,
				map[string]string{"bucket": a.Bucket, "key": a.Key})
			v.DownloadURL = s.ArtifactOrigin + artifactCapabilityPath + token
			v.DownloadExpiresAt = &expires
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// v1ArtifactContent is one artifact's bytes: text as it is, anything else as base64.
type v1ArtifactContent struct {
	Bucket   string `json:"bucket"`
	Key      string `json:"key"`
	Size     int    `json:"size"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

// v1ReadRunArtifact reads one artifact through the connector, as the viewer does.
func (s *Server) v1ReadRunArtifact(w http.ResponseWriter, r *http.Request) {
	run, err := s.artifactRun(w, r)
	if err != nil {
		return
	}
	bucket, key := r.URL.Query().Get("bucket"), r.URL.Query().Get("key")
	if !runProducedArtifact(run, bucket, key) {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	if s.Dispatcher != nil {
		if serves, known := s.Dispatcher.ServesArtifactBytes(run.ConnectorID); known && !serves {
			writeError(w, http.StatusServiceUnavailable, errArtifactsNotServed)
			return
		}
	}
	b, err := s.ArtifactBytes.FetchArtifact(r.Context(), ArtifactRequest{
		ConnectorID:    run.ConnectorID,
		Namespace:      run.ArgoNamespace,
		ArgoInstanceID: run.ArgoInstanceID,
		Bucket:         bucket,
		Key:            key,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, errors.New(artifactUnreadable))
		return
	}
	if len(b) > artifactRenderCap {
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Errorf("This artifact is over %d MiB. Use its downloadUrl instead.", artifactRenderCap>>20))
		return
	}
	out := v1ArtifactContent{Bucket: bucket, Key: key, Size: len(b), Encoding: "utf-8", Content: string(b)}
	if ct, _ := textRenderable(b); ct == "" {
		out.Encoding, out.Content = "base64", base64.StdEncoding.EncodeToString(b)
	}
	writeJSON(w, http.StatusOK, out)
}

// v1RunInput is one file for a run, as JSON. A multipart form, which the UI sends, is taken as well.
type v1RunInput struct {
	ConnectorID    string `json:"connectorId"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Artifact       string `json:"artifact"`
	Filename       string `json:"filename"`
	Content        []byte `json:"content"`
}

// v1UploadRunInput puts a file in the cluster's store before a run, like the Run
// dialog's attach. A JSON body is rebuilt as the form the UI's handler reads.
func (s *Server) v1UploadRunInput(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		s.uploadRunInput(w, r)
		return
	}
	body, err := readBodyUpTo(r, v1UploadLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var in v1RunInput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// A part with no filename reads as a plain field, not a file.
	if in.Filename == "" {
		in.Filename = in.Artifact
	}
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	for k, v := range map[string]string{"connectorId": in.ConnectorID, "namespace": in.Namespace,
		"argoInstanceId": in.ArgoInstanceID, "artifact": in.Artifact} {
		if err := mw.WriteField(k, v); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	part, err := mw.CreateFormFile("file", in.Filename)
	if err == nil {
		_, err = part.Write(in.Content)
	}
	if err == nil {
		err = mw.Close()
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	r.Body = io.NopCloser(&form)
	r.ContentLength = int64(form.Len())
	r.Header.Set("Content-Type", mw.FormDataContentType())
	s.uploadRunInput(w, r)
}
