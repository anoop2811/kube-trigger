package action

// PROTOTYPE survey: which shipped workflow steps load with the workflow
// module's compiler alone. Set VELA_DEFINITIONS to charts/vela-core/definitions.

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kubevela/pkg/cue/cuex"
	"github.com/kubevela/workflow/pkg/providers"
	"sigs.k8s.io/yaml"
)

func TestSurveyShippedSteps(t *testing.T) {
	dir := os.Getenv("VELA_DEFINITIONS")
	if dir == "" {
		t.Skip("VELA_DEFINITIONS not set")
	}
	providers.EnableExternalPackageForDefaultCompiler = false
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	importRe := regexp.MustCompile(`"vela/[a-z0-9/-]+"`)
	var lines []string
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		text := regexp.MustCompile(`\{\{[^}]*\}\}`).ReplaceAllString(string(raw), "vela-system")
		var def struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Schematic struct {
					Cue struct {
						Template string `json:"template"`
					} `json:"cue"`
				} `json:"schematic"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(text), &def); err != nil || def.Kind != "WorkflowStepDefinition" {
			continue
		}
		templ := def.Spec.Schematic.Cue.Template
		imports := strings.Join(importRe.FindAllString(templ, -1), " ")
		_, err := providers.DefaultCompiler.Get().CompileStringWithOptions(context.Background(), templ,
			cuex.WithExtraData("context", map[string]interface{}{"name": "n", "namespace": "ns", "stepName": "s", "stepSessionID": "id"}),
			cuex.DisableResolveProviderFunctions{})
		verdict := "LOADS"
		if err != nil {
			verdict = "FAILS: " + strings.SplitN(err.Error(), "\n", 2)[0]
		}
		engine := ""
		for _, w := range []string{"#Suspend", "#ConditionalWait", "#Wait", "#DoVar", "#Break"} {
			if strings.Contains(templ, w) {
				engine += " " + w
			}
		}
		lines = append(lines, def.Metadata.Name+" | "+verdict+" | "+imports+" | engine:"+engine)
	}
	sort.Strings(lines)
	for _, l := range lines {
		t.Log(l)
	}
}
