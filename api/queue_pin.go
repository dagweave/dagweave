package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// errWorkflowChangedWhileQueued is what a person reads on a run that was refused at
// release. The same words cover a run queued before fingerprints existed: it
// cannot be shown unchanged, so it is treated as changed.
var errWorkflowChangedWhileQueued = errors.New("The workflow changed while this run was queued, so it did not start. Start it again to run the current version.")

// startFingerprint is the sha256 of everything dispatch reads at release that a team
// member can edit and that ends up on what is submitted:
//
//   - the workflow graph and every step's settings, as stored (compiler.IRContentHash,
//     so dragging a box on the canvas is not an edit);
//   - each registry WorkflowTemplate the compiled manifest references, by the body
//     dispatch would install (the same lookup ensureTemplatesInstalled makes);
//   - the workflow's Git link (kind, repo, ref, path, commit), which decides whether
//     the run goes out by reference to a template kept in Git.
//
// The parameters and attached files the starter chose are already stored on the run
// and are not read again from anywhere else, so they need no place here. The
// placement, namespace and run identity come from cluster and team settings, not
// from the workflow, and are decided at release by design.
//
// ir is the stored workflow the caller already holds, so release fingerprints the
// very bytes it compiles.
func (s *Server) startFingerprint(run store.Run, ir []byte) (string, error) {
	irHash, err := compiler.IRContentHash(ir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "ir %s\n", irHash)

	// A workflow that does not compile references nothing yet; the IR hash still pins it.
	if runIR, err := forceWorkflowKind(ir); err == nil {
		if manifest, err := compiler.Compile(runIR); err == nil {
			if err := s.fingerprintTemplates(h, run, manifest); err != nil {
				return "", err
			}
		}
	}

	l, linked, err := s.linkOf(run.WorkflowID, run.OwnerID)
	if err != nil {
		return "", err
	}
	if linked {
		fmt.Fprintf(h, "link %q %q %q %q %q\n", l.Kind, l.Repo, l.Ref, l.Path, l.CommitSHA)
	} else {
		fmt.Fprint(h, "link none\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) fingerprintTemplates(h interface{ Write([]byte) (int, error) }, run store.Run, manifest []byte) error {
	if s.Templates == nil {
		return nil
	}
	fromGit, err := s.gitLinkedTemplateNames(run.OwnerID)
	if err != nil {
		return err
	}
	for _, ref := range referencedTemplates(manifest) {
		line := fmt.Sprintf("template %q cluster=%t ", ref.name, ref.clusterScope)
		if fromGit[ref.name] {
			// Kept in Git and applied by the cluster's own sync: its body is not ours to read.
			line += "git"
		} else {
			body, err := s.Templates.GetTemplate(run.OwnerID, ref.name)
			if errors.Is(err, store.ErrNotFound) && len(run.TeamIDs) > 0 {
				body, err = s.Templates.GetTeamTemplate(ref.name, run.TeamIDs)
			}
			switch {
			case errors.Is(err, store.ErrNotFound):
				line += "absent"
			case err != nil:
				return err
			default:
				sum, err := compiler.ChildContentHash(body)
				if err != nil {
					return err
				}
				line += sum
			}
		}
		fmt.Fprintln(h, line)
	}
	return nil
}

// checkStartFingerprint refuses a released run whose workflow is not the one it was
// queued with.
func (s *Server) checkStartFingerprint(run store.Run, ir []byte) error {
	if run.StartFingerprint == "" {
		return errWorkflowChangedWhileQueued
	}
	now, err := s.startFingerprint(run, ir)
	if err != nil {
		return err
	}
	if now != run.StartFingerprint {
		return errWorkflowChangedWhileQueued
	}
	return nil
}
