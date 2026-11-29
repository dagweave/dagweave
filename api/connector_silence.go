// What a caller is told when a connector read runs out of time. The commonest way
// to reach a "did not reply" message is a reply dagweave itself refused for
// being over connectorReadMaxBytes: the connector answered, connect-go discarded
// the message unparsed, and the ReportStatus stream died with it. Commands is a
// separate RPC and stays up, so the connector is connected and a message saying
// otherwise would be false.
package api

import (
	"fmt"
	"time"
)

// explainSilence says why nothing came back, in the order of what is actually
// known. A refused report is the specific answer and outranks the rest, because
// it says the connector answered and names what happened to the answer; askForLess
// is what this particular read should ask for instead, since a truthful message
// the reader cannot act on is half a message. Failing that, the reachability the
// dispatch paths already consult decides between the two vaguer sentences, and
// neither of them asks the reader a question the server is better placed to
// answer.
func (s *Server) explainSilence(connectorID string, waited time.Duration, askForLess string) error {
	if s.Dispatcher.RefusedOversizedReport(connectorID, waited) {
		return fmt.Errorf("the cluster answered, but its reply was over the %d-byte limit. Try again and %s",
			connectorReadMaxBytes, askForLess)
	}
	return s.explainReachability(connectorID, waited)
}

// explainLostAck asks the same question for a waiter whose own answer could not
// have been the refused message: a namespace or identity ack is a few hundred
// bytes. Whatever was refused belonged to somebody else, and what it cost this
// caller is the report stream the ack was riding on. The audit reason comes back
// with the sentence, off one read of the record, so the trail and the caller
// cannot disagree about why nothing came.
func (s *Server) explainLostAck(connectorID string, waited time.Duration) (string, error) {
	if s.Dispatcher.RefusedOversizedReport(connectorID, waited) {
		return "no_ack_oversized_report", fmt.Errorf("another reply from this cluster went over the %d-byte limit and cut the connection. Try again",
			connectorReadMaxBytes)
	}
	return "no_ack", s.explainReachability(connectorID, waited)
}

// explainReachability is what is left when no refusal is on record, which is most
// of the time: a connector that is slow, wedged, or gone. It names no size,
// because nothing here has any reason to think one was involved.
func (s *Server) explainReachability(connectorID string, waited time.Duration) error {
	if s.Dispatcher.CanReachConnector(connectorID) {
		return fmt.Errorf("the cluster is connected but didn't answer within %s. Try again in a minute", waited)
	}
	return fmt.Errorf("the cluster isn't connected, so nothing answered within %s. Check that its Dagweave connector is running", waited)
}
