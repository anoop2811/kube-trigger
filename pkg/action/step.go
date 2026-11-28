/*
Copyright 2026 The KubeVela Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package action

// PROTOTYPE: runs a KubeVela WorkflowStepDefinition as a trigger action.

import (
	"context"
	"encoding/json"
	"fmt"

	"cuelang.org/go/cue"

	"github.com/kubevela/pkg/cue/cuex"
	"github.com/kubevela/pkg/util/template/definition"
	workflowv1alpha1 "github.com/kubevela/workflow/api/v1alpha1"
	wfcontext "github.com/kubevela/workflow/pkg/context"
	"github.com/kubevela/workflow/pkg/cue/process"
	"github.com/kubevela/workflow/pkg/providers"
	providertypes "github.com/kubevela/workflow/pkg/providers/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var stepDefinitionKind = schema.GroupVersionKind{Group: "core.oam.dev", Version: "v1beta1", Kind: "WorkflowStepDefinition"}

// loadStepTemplate reads the CUE template of the WorkflowStepDefinition name.
func loadStepTemplate(ctx context.Context, cli client.Client, name string) (string, error) {
	def := &unstructured.Unstructured{}
	def.SetGroupVersionKind(stepDefinitionKind)
	if err := cli.Get(ctx, client.ObjectKey{Namespace: definition.NamespaceFrom(ctx), Name: name}, def); err != nil {
		return "", err
	}
	templ, found, err := unstructured.NestedString(def.Object, "spec", "schematic", "cue", "template")
	if err != nil {
		return "", err
	}
	if !found || templ == "" {
		return "", fmt.Errorf("workflow step %s has no CUE template", name)
	}
	return templ, nil
}

// stepAction records what a step asked the workflow engine to do. A trigger
// has no engine behind it, so anything but finishing is reported as an error.
type stepAction struct {
	asked   string
	message string
}

func (a *stepAction) set(asked, message string) {
	if a.asked == "" {
		a.asked, a.message = asked, message
	}
}

func (a *stepAction) Suspend(message string)   { a.set("suspend", message) }
func (a *stepAction) Resume(_ string)          {}
func (a *stepAction) Terminate(message string) { a.set("terminate", message) }
func (a *stepAction) Wait(message string)      { a.set("wait", message) }
func (a *stepAction) Fail(message string)      { a.set("fail", message) }
func (a *stepAction) Message(_ string)         {}
func (a *stepAction) GetStatus() workflowv1alpha1.StepStatus {
	return workflowv1alpha1.StepStatus{}
}

// runStep runs a workflow step's template once, with the trigger's context.
func runStep(ctx context.Context, cli client.Client, templ string, properties any, contextData map[string]interface{}) (rErr error) {
	// A provider written for the workflow engine may assume more of it than
	// is here. That must not take the worker down.
	defer func() {
		if r := recover(); r != nil {
			rErr = fmt.Errorf("step cannot run as a trigger action: %v", r)
		}
	}()
	// Steps read context.name and context.namespace, which a workflow sets to
	// its Application or WorkflowRun. Here they are the source object's.
	contextData, err := withStepContext(contextData)
	if err != nil {
		return err
	}
	name, _ := contextData["name"].(string)
	namespace, _ := contextData["namespace"].(string)
	act := &stepAction{}
	// A workflow context that lives only for this run: nothing is stored in
	// the cluster, so a step cannot pick up where an earlier run left off.
	wfCtx := new(wfcontext.WorkflowContext)
	if err := wfCtx.LoadFromConfigMap(ctx, corev1.ConfigMap{Data: map[string]string{}}); err != nil {
		return err
	}
	pCtx := process.NewContext(process.ContextData{Name: name, Namespace: namespace, Ctx: ctx})
	pCtx.PushData("stepSessionID", "trigger")
	rctx := providertypes.WithRuntimeParams(ctx, providertypes.RuntimeParams{
		WorkflowContext: wfCtx,
		ProcessContext:  pCtx,
		Action:          act,
	})
	rctx = context.WithValue(rctx, providertypes.KubeClientKey, cli)

	var v cue.Value
	v, err = providers.DefaultCompiler.Get().CompileStringWithOptions(rctx, templ,
		cuex.WithExtraData("parameter", properties), cuex.WithExtraData("context", contextData))
	switch act.asked {
	case "fail":
		return fmt.Errorf("step failed: %s", act.message)
	case "wait":
		return fmt.Errorf("step is waiting: %s", act.message)
	case "suspend", "terminate":
		return fmt.Errorf("step asked to %s, which a trigger cannot do: %s", act.asked, act.message)
	}
	if err != nil {
		return err
	}
	return v.Err()
}

// withStepContext returns the trigger's context as plain JSON data, with the
// name, namespace and stepName a workflow step expects added.
func withStepContext(contextData map[string]interface{}) (map[string]interface{}, error) {
	b, err := json.Marshal(contextData)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	name, _, _ := unstructured.NestedString(out, "data", "metadata", "name")
	namespace, _, _ := unstructured.NestedString(out, "data", "metadata", "namespace")
	if namespace == "" {
		namespace = "default"
	}
	for k, v := range map[string]interface{}{"name": name, "namespace": namespace, "stepName": "trigger", "stepSessionID": "trigger"} {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out, nil
}

// Exists reports whether name is a trigger action or, failing that, a
// workflow step.
func Exists(ctx context.Context, cli client.Client, name string) error {
	_, err := definition.NewTemplateLoader(ctx, cli).LoadTemplate(ctx, name, definition.WithType("trigger-action"))
	if err == nil {
		return nil
	}
	if _, stepErr := loadStepTemplate(ctx, cli, name); stepErr != nil {
		return fmt.Errorf("%v; %w", err, stepErr)
	}
	return nil
}
