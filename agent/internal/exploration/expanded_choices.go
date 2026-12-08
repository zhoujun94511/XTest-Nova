package exploration

// Some in-page menus keep the underlying controls visible to accessibility.
// Recognize their opening transition using the changed toggle and the retained
// background. A changed label on its own is insufficient evidence of a menu.
func newlyExpandedChoices(before, after Analysis, trigger Action) map[string]bool {
	if trigger.Type != "tap" || !navigationControl(trigger) || !trigger.Bounds.Valid() ||
		after.NodeCount <= before.NodeCount || len(after.Actions) <= len(before.Actions) {
		return nil
	}
	previous := make(map[string]bool, len(before.Actions))
	for _, a := range before.Actions {
		previous[a.ID] = true
	}
	retained := 0
	replaced := false
	options := map[string]bool{}
	for _, a := range after.Actions {
		if a.ID == trigger.ID {
			return nil
		}
		if previous[a.ID] {
			retained++
			continue
		}
		if a.Type != "tap" {
			continue
		}
		if a.Bounds == trigger.Bounds && a.Class == trigger.Class {
			replaced = true
			continue
		}
		if navigationControl(a) && !isVisibleBackControl(a) && (a.ResourceID != "" || a.Text != "" || a.Description != "") {
			options[a.ID] = true
		}
	}
	if !replaced || retained < 1 || retained*2 < len(before.Actions)-1 || len(options) < 2 {
		return nil
	}
	return options
}
