// An input artifact is a file the person starting a run hands to the workflow,
// and it travels one of two ways. A text file small enough to fit rides the
// compiled manifest as an Argo raw artifact, which asks nothing of the cluster.
// Anything else (a binary file, or more than the manifest will carry) is written into the
// user's own object store by the connector at dispatch, and the manifest
// carries the key it landed under instead of the bytes.
package api

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/store"
)

// maxInputArtifacts bounds how many files one run may carry. The byte cap below
// bounds their content and not the list, so without this a thousand empty
// uploads are a thousand entries in spec.arguments.artifacts and no bytes at all.
const maxInputArtifacts = 8

// maxInputArtifactBytes is how much attached content one run may put on the
// manifest. It is a fork, not a refusal: a run over it takes the
// upload path instead.
//
// The manifest travels on SubmitWorkflow, which connectorSendMaxBytes caps at
// 4 MiB, and lands as a single Kubernetes object, which etcd caps at about
// 1.5 MiB. Raw content is a YAML double-quoted scalar, so a file of control
// bytes leaves here six times its own size (\uXXXX each): 128 KiB of the worst
// content anyone can send is 768 KiB of manifest, and that clears both.
const maxInputArtifactBytes = 128 << 10

// maxUploadArtifactBytes is how much one run request may carry inline, and the
// bound that decides it is the browser's, not the cluster's. Such an upload rides
// the run request as base64, so a file weighs 4/3 of itself against readBody's
// 1 MiB maxBody: 768 KiB of content is a body of exactly maxBody with no room
// for the request around it, and the next round number down is this one.
//
// It is not the outer limit on what one run may attach: a file uploaded on its
// own route is bounded by maxHandleUploadBytes per file and counts nothing here.
const maxUploadArtifactBytes = 512 << 10

// maxFilenameBytes is the longest filename an upload may carry. It is not a
// bound of ours: the name is the last segment of the key the connector builds,
// and its own check refuses anything longer.
const maxFilenameBytes = 255

// runFile is one attached file: the bytes, and the name whoever attached it had
// for the file. That name is the only human-readable segment of the key an
// upload lands under, so without it the object is called input-data and not
// quarterly.csv. It is empty when there was no name to give, and the upload then
// falls back to the argument's name.
//
// Content is base64 on the wire (which is what encoding/json does with []byte),
// because encoding/json answers an invalid UTF-8 byte by
// substituting U+FFFD: a binary file sent as a JSON string arrives already
// corrupted and there is nothing left to refuse. A byte cap on a JSON string
// would count escaping too, not the file.
//
// Bucket and key are set instead of the content for a file that went up on its
// own route before the run existed, where dagweave never held the bytes. That is
// the whole of what is kept about it, and it is why such a run cannot be re-run.
type runFile struct {
	Filename string `json:"filename,omitempty"`
	Content  []byte `json:"content"`
	Bucket   string `json:"bucket,omitempty"`
	Key      string `json:"key,omitempty"`
}

// stored reports whether this file is already in the cluster's object store, so
// nothing has to be sent for it at dispatch and nothing can be replayed from it.
func (f runFile) stored() bool { return f.Key != "" }

// UnmarshalJSON also takes the shape this had before it carried a filename (a
// bare base64 string), which is what a client written against that shape sends
// and what older run rows hold. Either way it decodes to
// content with no filename, so both land on the same fallback.
func (f *runFile) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var content []byte
		if err := json.Unmarshal(data, &content); err != nil {
			return fmt.Errorf("the content has to be base64: %w", err)
		}
		*f = runFile{Content: content}
		return nil
	}
	type plain runFile
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = runFile(v)
	return nil
}

// checkInputArtifacts holds every limit on what one run may attach: how many
// files, how much they weigh together, and whether each filename is one the
// cluster's store will take. All three are properties of the request alone, so
// they are answered before there is a workflow, a cluster or a row.
func checkInputArtifacts(files map[string]runFile) (map[string]runFile, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) > maxInputArtifacts {
		return nil, fmt.Errorf("A run takes up to %d files, and this one has %d. Remove some and try again.",
			maxInputArtifacts, len(files))
	}

	total := 0
	for _, name := range sortedKeys(files) {
		if err := checkFilename(name, files[name].Filename); err != nil {
			return nil, err
		}
		total += len(files[name].Content)
	}
	if total > maxUploadArtifactBytes {
		return nil, fmt.Errorf("These files add up to %d bytes, over the %d-byte limit for one run. Attach smaller files.",
			total, maxUploadArtifactBytes)
	}
	return files, nil
}

// checkFilename refuses a name instead of repairing one, on the same terms the
// connector's own checkFilename uses: path.Base would store "../../etc/passwd"
// as "passwd" and would leave `..\..\secret` alone, and a store that silently
// renames what it was handed is worse than one that says no. The connector
// refuses again on the far side; refusing here too makes the answer a
// 400 naming the file instead of a 502 about the cluster, and keeps an
// earlier file in the same run out of somebody's bucket.
//
// An empty name is not refused. That is the browser having no name to give, and
// the upload falls back to the argument's name.
func checkFilename(artifact, name string) error {
	reason := ""
	switch {
	case name == "":
		return nil
	case len(name) > maxFilenameBytes:
		reason = fmt.Sprintf("is %d bytes long, over the %d-byte limit", len(name), maxFilenameBytes)
	case !utf8.ValidString(name):
		reason = "isn't valid UTF-8"
	case strings.ContainsAny(name, `/\`):
		reason = "contains a slash"
	case name == "." || name == ".." || name != path.Clean(name):
		reason = "is a path, not a filename"
	case strings.ContainsFunc(name, isControlByte):
		reason = "contains a control character"
	}
	if reason == "" {
		return nil
	}
	return fmt.Errorf("The file %q can't be attached to %s because its name %s. Rename it and try again.", name, artifact, reason)
}

// isControlByte is the connector's own test, C0 plus DEL, not
// unicode.IsControl: what is being named is a path segment in somebody's store.
func isControlByte(r rune) bool { return r < 0x20 || r == 0x7f }

// splitRunFiles says which way a run's attachments travel. All of them take the
// same path, because a run is only as capable as its neediest file: one binary
// file already needs the cluster's object store, and sending its neighbour by
// the other route would buy nothing and put two shapes on one manifest.
//
// The rule is a function of the content alone, so a run released from the queue
// an hour later, or re-run next week, is decided the same way it was the first
// time without anything having to record which path it took.
// The manifest path drops the filename, because a raw artifact is bytes on the
// argument and has nowhere to put one. Nothing is lost: the fork is a function of
// the content, so a file that rides the manifest rides it on every later run too.
// A file already in the store sits out of the fork and does not drag its
// neighbours with it. The neediest-file rule above avoids a second
// permission and a second round trip for a file that needed neither, and a stored
// file costs no dispatch-time send at all; mergeRunArtifacts writes both shapes
// onto one manifest already.
func splitRunFiles(files map[string]runFile) (raw map[string]string, uploads map[string]runFile) {
	if len(files) == 0 {
		return nil, nil
	}
	uploads = map[string]runFile{}
	pending := map[string]runFile{}
	total := 0
	toStore := false
	for name, f := range files {
		if f.stored() {
			uploads[name] = f
			continue
		}
		pending[name] = f
		if !utf8.Valid(f.Content) {
			toStore = true
		}
		total += len(f.Content)
	}
	if total > maxInputArtifactBytes {
		toStore = true
	}
	if toStore {
		for name, f := range pending {
			uploads[name] = f
		}
		return nil, uploads
	}
	if len(pending) > 0 {
		raw = make(map[string]string, len(pending))
		for name, f := range pending {
			raw[name] = string(f.Content)
		}
	}
	if len(uploads) == 0 {
		uploads = nil
	}
	return raw, uploads
}

// runFilesJSON marshals one of the two columns a run's files live in, leaving an
// empty one NULL instead of writing an object with nothing in it.
func runFilesJSON[V string | runFile](files map[string]V) (json.RawMessage, error) {
	if len(files) == 0 {
		return nil, nil
	}
	return json.Marshal(files)
}

// runFiles reads back everything a run was started with, both columns as one map,
// which is what a re-run hands to dispatchRun to have the choice made again. The
// raw column's values are the file's text; the upload column's are the bytes and
// the filename, so a re-run's object is named the same as the original's.
func runFiles(r store.Run) (map[string]runFile, error) {
	out := map[string]runFile{}
	if len(r.InputArtifacts) > 0 {
		var raw map[string]string
		if err := json.Unmarshal(r.InputArtifacts, &raw); err != nil {
			return nil, err
		}
		for name, content := range raw {
			out[name] = runFile{Content: []byte(content)}
		}
	}
	if len(r.UploadArtifacts) > 0 {
		var uploads map[string]runFile
		if err := json.Unmarshal(r.UploadArtifacts, &uploads); err != nil {
			return nil, err
		}
		for name, f := range uploads {
			out[name] = f
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// mergeRunArtifacts replaces the source of each named workflow-level artifact
// argument with the file the caller attached: a raw artifact carrying the
// content for the manifest path, an s3 key for the ones the connector uploaded.
// It returns the manifest untouched when nothing is attached, so a run without
// an upload stays byte-identical.
//
// The entry is replaced and not added to. Argo resolves an input artifact by
// assigning the whole argument over the declaration and keeping only path, mode
// and recurseMode from it (ProcessArgs in workflow/common/util.go), so name plus
// one location is everything an argument ever contributes, and leaving the old
// s3 or git block beside a new raw one is two locations where Argo wants one.
// The rewrite goes through the slice the parsed document already holds, so there
// is no list to assign back and no path on which a manifest that declares no
// artifacts at all has one written into it.
//
// A name the workflow does not declare is an error, which is Argo's own answer
// to the same mistake ("artifact override(s) matched no artifact"). Inventing the
// argument instead would let an upload that nothing consumes look like it worked.
// Nothing here reads a source from the caller: both blocks are built on this
// side, and the key in the s3 one is the connector's own, so an upload cannot
// point the user's cluster at a location of its own choosing.
func mergeRunArtifacts(manifest []byte, raw map[string]string, keys map[string]string) ([]byte, error) {
	if len(raw) == 0 && len(keys) == 0 {
		return manifest, nil
	}
	doc, list, err := parseRunArtifacts(manifest)
	if err != nil {
		return nil, err
	}

	unmatched := map[string]map[string]any{}
	for name, content := range raw {
		unmatched[name] = map[string]any{"raw": map[string]any{"data": content}}
	}
	for name, key := range keys {
		unmatched[name] = map[string]any{"s3": map[string]any{"key": key}}
	}
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := entry["name"].(string)
		location, ok := unmatched[name]
		if !ok {
			continue
		}
		delete(unmatched, name)
		merged := map[string]any{"name": name}
		for k, v := range location {
			merged[k] = v
		}
		list[i] = merged
	}
	if len(unmatched) > 0 {
		return nil, undeclaredArtifacts(sortedKeys(unmatched))
	}
	return yaml.Marshal(doc)
}

// checkRunArtifactNames refuses a name the workflow does not declare before
// anything is sent anywhere. mergeRunArtifacts catches the same mistake, but it
// runs after the upload, and a file already written into somebody's bucket
// cannot be taken back by a 400.
func checkRunArtifactNames(manifest []byte, files map[string]runFile) error {
	if len(files) == 0 {
		return nil
	}
	_, list, err := parseRunArtifacts(manifest)
	if err != nil {
		return err
	}
	declared := map[string]bool{}
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := entry["name"].(string); name != "" {
			declared[name] = true
		}
	}
	var missing []string
	for _, name := range sortedKeys(files) {
		if !declared[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return undeclaredArtifacts(missing)
	}
	return nil
}

// parseRunArtifacts reads a compiled manifest and hands back the document plus
// the spec.arguments.artifacts entries, which is the same slice the document
// holds, not a copy of it.
func parseRunArtifacts(manifest []byte) (map[string]any, []any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, nil, err
	}
	spec, _ := doc["spec"].(map[string]any)
	args, _ := spec["arguments"].(map[string]any)
	list, _ := args["artifacts"].([]any)
	return doc, list, nil
}

// undeclaredArtifacts is the one refusal both checks above give, so a file
// attached to a name nobody asked for reads the same wherever it was caught.
func undeclaredArtifacts(names []string) error {
	return fmt.Errorf("This workflow has no input artifact named %s. Attach files only to the artifacts it asks for.",
		strings.Join(names, ", "))
}

// sortedKeys gives every caller above a deterministic order, so the artifact a
// refusal names is the same one on every run and not whichever the map
// happened to yield first.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
