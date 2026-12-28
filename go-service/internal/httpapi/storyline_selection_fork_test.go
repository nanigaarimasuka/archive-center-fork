package httpapi

import "strings"

// formatStorylinesForSupervisor writes a selection as text, for the tests.
func formatStorylinesForSupervisor(selection storylineSupervisorSelection) string {
	lines := []string{}
	if len(selection.Selected) > 0 {
		lines = append(lines, "[Storylines]")
		for _, entry := range selection.Selected {
			text := strings.TrimSpace(entry.Item.CurrentContext)
			if text == "" {
				text = strings.TrimSpace(entry.Item.Name)
			}
			lines = append(lines, "- "+text)
		}
	}
	if len(selection.Resolved) > 0 {
		lines = append(lines, "[Resolved Storylines Summary]")
		for _, entry := range selection.Resolved {
			lines = append(lines, "- "+entry.Item.Name)
		}
	}
	return strings.Join(lines, "\n")
}
