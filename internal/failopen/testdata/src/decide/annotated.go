package decide

// A recorded fail-open: the branch stays, and the register says so.
func (s *Server) recorded(team, user string) bool {
	ts, ok := s.teamStore()
	if !ok {
		//failopen:allow recorded open=true 0326-the-error-that-became-an-answer.md -- teams are off in this deployment, so there is no roster to check against
		return true
	}
	if _, err := ts.Membership(team, user); err != nil {
		//failopen:allow recorded open=false 0326-the-error-that-became-an-answer.md -- a membership read that failed is not a membership
		return false
	}
	return true
}

// An allow pasted out of another function names the one it came from.
func (s *Server) pasted(team, user string) bool {
	ts, ok := s.teamStore()
	if !ok {
		//failopen:allow recorded open=true 0326-the-error-that-became-an-answer.md -- copied from the function above
		return true // want `the allow above names recorded but sits in pasted`
	}
	_, err := ts.Membership(team, user)
	return err == nil
}

// An allow has to vouch for the value the branch actually returns.
func (s *Server) mismatched(owner string) bool {
	ts, ok := s.teamStore()
	if !ok {
		//failopen:allow mismatched open=true 0326-the-error-that-became-an-answer.md -- the branch below says otherwise
		return false // want `the allow above says open=true but the branch returns false`
	}
	_, err := ts.Team(owner)
	return err == nil
}

//failopen:allow ghost open=true 0326-the-error-that-became-an-answer.md -- the branch it spoke for is gone
var ghost = 1 // want `this allow sits on a line the pass does not flag`

//failopen:allow nothing like the grammar
var malformed = 2 // want `an allow reads`
