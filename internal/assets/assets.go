package assets

import _ "embed"

//go:embed change_guide.md
var ChangeGuideTemplate string

//go:embed project_brief.md
var ProjectBriefTemplate string

//go:embed lenses/analyst.md
var analystLensPlaybook string

//go:embed lenses/architect.md
var architectLensPlaybook string

//go:embed lenses/planner.md
var plannerLensPlaybook string

//go:embed lenses/qa.md
var qaLensPlaybook string

// LensPlaybook returns the embedded compact playbook for a named lens.
func LensPlaybook(kind string) (string, bool) {
	switch kind {
	case "analyst":
		return analystLensPlaybook, true
	case "architect":
		return architectLensPlaybook, true
	case "planner":
		return plannerLensPlaybook, true
	case "qa":
		return qaLensPlaybook, true
	default:
		return "", false
	}
}
