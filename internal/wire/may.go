package wire

// may has the kinds that each role may send after Hello. What is not here is refused.
var may = map[Role]map[string]bool{
	Owner: set(KindSubmit, KindWait, KindLeave, KindHold, KindDone, KindRelease, KindCancel, KindRead, KindDrop, KindPause, KindAllow, KindGauge, KindGauged),
	CI:    set(KindSubmit, KindWait, KindLeave, KindHold, KindDone, KindRelease, KindCancel, KindRead, KindGauge, KindGauged),
	View:  set(KindRead),
	Agent: set(KindReport, KindSeen, KindLimited, KindGauge, KindGauged),
}

func set(kinds ...string) map[string]bool {
	m := map[string]bool{}
	for _, k := range kinds {
		m[k] = true
	}
	return m
}

// May says whether a role may send a line of this kind after [Hello]. An unknown role may send nothing, and nobody an unknown kind.
// It knows only the kind: that CI and an agent speak for their own machines alone is for the controller to check.
func May(r Role, kind string) bool { return may[r][kind] }
