package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/workflow"
	actool "github.com/Autumn-27/norma/tool"
)

const maxWorkflowOutputRead = 32 << 10

func (t *ToolSet) readWorkflowOutput() actool.CoreTool {
	return t.readExpTool("read_workflow_output", "Read a bounded portion of a validated artifact produced by a declared prerequisite objective in this task. The source objective and output name are looked up from the immutable workflow snapshot; arbitrary paths and cross-task reads are not accepted.", obj(map[string]any{
		"objective_id": str("declared prerequisite objective that produced the output"),
		"output":       str("declared output name from that objective"),
		"json_pointer": str("optional JSON Pointer into a structured output, such as /items/0/name"),
		"offset":       intp("optional byte offset within the selected text or JSON value; default 0"),
		"max_bytes":    intp("optional output cap, 1..32768 bytes; default 12000"),
	}, "objective_id", "output"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		if t.workflowSnapshot == nil || t.workflowObjectiveID == "" {
			return actool.Errorf("workflow artifact reads are available only for an associated workflow objective"), nil
		}
		var args struct {
			ObjectiveID string `json:"objective_id"`
			Output      string `json:"output"`
			JSONPointer string `json:"json_pointer"`
			Offset      int    `json:"offset"`
			MaxBytes    int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(in, &args); err != nil {
			return actool.Errorf("invalid workflow output request"), nil
		}
		if args.Offset < 0 {
			return actool.Errorf("offset must not be negative"), nil
		}
		limit := args.MaxBytes
		if limit == 0 {
			limit = 12000
		}
		if limit < 1 || limit > maxWorkflowOutputRead {
			return actool.Errorf(fmt.Sprintf("max_bytes must be between 1 and %d", maxWorkflowOutputRead)), nil
		}
		producer, ok := workflowObjective(t.workflowSnapshot, args.ObjectiveID)
		if !ok || !containsString(t.workflowSnapshot.Definition, t.workflowObjectiveID, args.ObjectiveID) {
			return actool.Errorf("source objective must be a declared dependency of the current objective"), nil
		}
		output, ok := producer.Outputs[args.Output]
		if !ok {
			return actool.Errorf("output is not declared by the source objective"), nil
		}
		state, observed, err := collectWorkflowState(*t.workflowSnapshot, t.ts, t.taskID, t.workBase, nil)
		if err != nil {
			return actool.Errorf("workflow output state unavailable: " + err.Error()), nil
		}
		_ = state
		artifact, ok := observed.Artifacts[args.ObjectiveID][args.Output]
		if !ok || !artifact.Exists || !artifact.Produced || !artifact.Valid || artifact.Path == "" {
			return actool.Errorf("declared output is missing, has no trusted worker receipt, or failed validation"), nil
		}
		var raw []byte
		artifactPath := ""
		for _, intent := range observed.Intents[args.ObjectiveID] {
			intentID, err := strconv.ParseInt(intent.ID, 10, 64)
			if err != nil || intentID <= 0 || intent.State == "deleted" {
				continue
			}
			receipt, ok := observed.ArtifactReceipts[args.ObjectiveID][args.Output][intent.ID]
			if !ok {
				continue
			}
			candidate := inspectWorkflowArtifact(t.workBase, t.taskID, intentID, output.Artifact, output.Schema, workflowArtifactLimit(*t.workflowSnapshot), &receipt)
			if !candidate.Exists || !candidate.Valid {
				continue
			}
			var fingerprint workflowArtifactFingerprint
			raw, fingerprint, err = readWorkflowArtifactSnapshot(t.workBase, t.taskID, intentID, output.Artifact, workflowArtifactLimit(*t.workflowSnapshot))
			if err != nil {
				return actool.Errorf("workflow output could not be read safely: " + err.Error()), nil
			}
			if !workflowReceiptMatches(fingerprint, receipt, intent.ID, output.Artifact) {
				return actool.Errorf("workflow output changed after its trusted worker receipt was recorded"), nil
			}
			artifactPath = candidate.Path
			break
		}
		if artifactPath == "" {
			return actool.Errorf("declared output could not be reopened within its producing intent workspace"), nil
		}
		selected := raw
		if args.JSONPointer != "" {
			if output.Schema == nil {
				return actool.Errorf("json_pointer is available only for structured outputs"), nil
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return actool.Errorf("validated JSON output could not be decoded"), nil
			}
			value, ok = jsonPointerValue(value, args.JSONPointer)
			if !ok {
				return actool.Errorf("json_pointer does not exist in the declared output"), nil
			}
			selected, err = json.Marshal(value)
			if err != nil {
				return actool.Errorf("selected JSON value could not be encoded"), nil
			}
		}
		if args.Offset > len(selected) {
			return actool.Errorf("offset exceeds the selected output size"), nil
		}
		end := min(len(selected), args.Offset+limit)
		text := strings.ToValidUTF8(string(selected[args.Offset:end]), "�")
		return actool.Text(fmt.Sprintf("Validated workflow output %s.%s from %s (%d..%d of %d bytes):\n%s", args.ObjectiveID, args.Output, artifactPath, args.Offset, end, len(selected), text)), nil
	})
}

func containsString(def workflow.Definition, currentID, sourceID string) bool {
	current, ok := workflowObjective(&workflow.TaskSnapshot{Definition: def}, currentID)
	if !ok {
		return false
	}
	for _, dependency := range current.DependsOn {
		if dependency == sourceID {
			return true
		}
	}
	return false
}

func workflowArtifactLimit(snapshot workflow.TaskSnapshot) int {
	limit := snapshot.Definition.Resources.MaxArtifactBytes
	if limit <= 0 {
		return defaultWorkflowArtifactBytes
	}
	return min(limit, 64<<20)
}

type workflowArtifactFingerprint struct {
	Exists bool
	Size   int64
	SHA256 string
}

func workflowReceiptMatches(fingerprint workflowArtifactFingerprint, receipt workflow.ArtifactReceiptObservation, intentID, relative string) bool {
	return fingerprint.Exists && receipt.IntentID == intentID && receipt.Path == relative &&
		receipt.Size == fingerprint.Size && strings.EqualFold(receipt.SHA256, fingerprint.SHA256)
}

func readWorkflowArtifactSnapshot(workDir string, taskID, intentID int64, relative string, maxBytes int) ([]byte, workflowArtifactFingerprint, error) {
	var fingerprint workflowArtifactFingerprint
	if workDir == "" || relative == "" || path.IsAbs(relative) || filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" || strings.Contains(relative, "\\") {
		return nil, fingerprint, fmt.Errorf("invalid artifact reference")
	}
	clean := filepath.Clean(filepath.FromSlash(relative))
	if clean != relative || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, fingerprint, fmt.Errorf("invalid artifact reference")
	}
	runDir := filepath.Join(workDir, "tasks", strconv.FormatInt(taskID, 10), "i"+strconv.FormatInt(intentID, 10))
	root, err := os.OpenRoot(runDir)
	if err != nil {
		return nil, fingerprint, err
	}
	defer root.Close()
	info, err := root.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fingerprint, nil
		}
		return nil, fingerprint, err
	}
	fingerprint.Exists = true
	fingerprint.Size = info.Size()
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fingerprint, fmt.Errorf("artifact is not a regular file")
	}
	if info.Size() > int64(maxBytes) {
		return nil, fingerprint, fmt.Errorf("artifact exceeds configured size limit")
	}
	f, err := root.Open(clean)
	if err != nil {
		return nil, fingerprint, err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return nil, fingerprint, fmt.Errorf("artifact changed while opening safely")
	}
	content, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, fingerprint, err
	}
	if len(content) > maxBytes {
		return nil, fingerprint, fmt.Errorf("artifact exceeds configured size limit")
	}
	afterInfo, err := f.Stat()
	if err != nil || afterInfo.Size() != info.Size() || !afterInfo.ModTime().Equal(info.ModTime()) {
		return nil, fingerprint, fmt.Errorf("artifact changed while being read")
	}
	fingerprint.Size = int64(len(content))
	digest := sha256.Sum256(content)
	fingerprint.SHA256 = hex.EncodeToString(digest[:])
	return content, fingerprint, nil
}

func jsonPointerValue(value any, pointer string) (any, bool) {
	if pointer == "" {
		return value, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	for _, part := range strings.Split(pointer[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch current := value.(type) {
		case map[string]any:
			next, ok := current[part]
			if !ok {
				return nil, false
			}
			value = next
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current) {
				return nil, false
			}
			value = current[index]
		default:
			return nil, false
		}
	}
	return value, true
}
