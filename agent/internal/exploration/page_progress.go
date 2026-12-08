package exploration

// Only cardinalities leave the device. Both sets contain distinct ordinary
// candidate identities before and after the verified tap.
type PageProgressEvidence struct {
	BreakBefore bool `json:"breakBefore,omitempty"`
	Common      int  `json:"common"`
	Union       int  `json:"union"`
	Added       int  `json:"added"`
	NewState    bool `json:"newState"`
	NewEdge     bool `json:"newEdge"`
}

func pageCandidateKeys(actions []Action) map[string]bool {
	keys := make(map[string]bool)
	for _, a := range actions {
		if !a.Recovery && !a.Backtrack && a.SpecialKind == "" {
			keys[semanticActionKey(a)] = true
		}
	}
	return keys
}

func comparePageCandidates(before, after []Action) *PageProgressEvidence {
	left, right := pageCandidateKeys(before), pageCandidateKeys(after)
	e := &PageProgressEvidence{}
	for key := range right {
		if left[key] {
			e.Common++
		} else {
			e.Added++
		}
	}
	e.Union = len(left) + e.Added
	return e
}
