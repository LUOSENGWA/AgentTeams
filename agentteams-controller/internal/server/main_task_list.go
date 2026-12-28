package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss"
)

// Main-task plans are authoritative Task records, not synthetic Projects.
// Expand planned children too: they may not have execution records until ready.
func (h *ProjectHandler) appendMainTasks(ctx context.Context, tasks []teamTask, prefixes []string, accessible map[string]bool, teamFilter string) ([]teamTask, error) {
	positions := map[string]int{}
	for i, t := range tasks {
		positions[t.TeamID+"\x00"+t.TaskID] = i
	}
	for _, prefix := range prefixes {
		if accessible != nil && !accessible[prefix] {
			continue
		}
		team := teamFromPrefix(prefix)
		if teamFilter != "" && team != teamFilter {
			continue
		}
		taskPrefix := strings.TrimSuffix(prefix, "projects/") + "tasks/"
		children, err := h.oss.ListObjects(ctx, taskPrefix)
		if err != nil {
			return nil, err
		}
		records := map[string]map[string]any{}
		type readResult struct {
			record map[string]any
			err    error
		}
		results := make([]readResult, len(children))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, child := range children {
			key, ok := metaKeyFromListResult(taskPrefix, child)
			if parts := strings.Split(child, "/"); len(parts) == 2 && parts[1] == "meta.json" {
				key, ok = taskPrefix+child, true
			}
			if !ok {
				continue
			}
			sem <- struct{}{}
			wg.Add(1)
			go func(i int, key string) {
				defer wg.Done()
				defer func() { <-sem }()
				b, err := h.oss.GetObject(ctx, key)
				if errors.Is(err, os.ErrNotExist) {
					return
				}
				if err != nil {
					results[i].err = err
					return
				}
				results[i].err = json.Unmarshal(b, &results[i].record)
			}(i, key)
		}
		wg.Wait()
		for _, result := range results {
			if result.err != nil {
				// A single unreadable/malformed task record (e.g. a meta.json
				// left truncated by a non-atomic write, or a legacy record
				// written before the current task model) must not fail the
				// whole index: skip it, as the project scan skips malformed
				// meta.json. Only a store-availability fault means the state
				// is unknown, so that one still fails closed (503).
				if errors.Is(result.err, oss.ErrStorageUnavailable) {
					return nil, result.err
				}
				continue
			}
			id := coordinationString(result.record, "task_id")
			if isSafeTaskID(id) {
				records[id] = result.record
			}
		}
		for id, main := range records {
			if coordinationString(main, "task_kind") != "main" {
				continue
			}
			project := coordinationString(main, "project_id")
			add := func(record map[string]any, parent string) {
				nodeBytes, _ := json.Marshal(record)
				var node projectTaskMeta
				_ = json.Unmarshal(nodeBytes, &node)
				if label := taskDisplayTitle(record); label != "" {
					node.Title = label
				}
				if node.Title == "" {
					node.Title = coordinationString(record, "task_title")
				}
				if node.Title == "" {
					node.Title = node.TaskID
				}
				node.Spec = ""
				if parent != "" {
					node.ParentTaskID = parent
				}
				row := teamTask{Archived: main["task_archived"] == true && coordinationString(main, "room_id") == "", Deleted: record["deleted"] == true || coordinationString(record, "deleted_at") != "", projectTaskMeta: node, ProjectID: project, TeamID: team, MainTaskID: id, TaskKind: coordinationString(record, "task_kind"), RoomID: coordinationString(main, "room_id"), SourceRoomID: coordinationString(main, "source_room_id"), CreatedAt: coordinationString(record, "created_at")}
				if parent != "" && (node.Status == "assigned" || node.Status == "in_progress" || node.Status == "submitted" || node.Status == "blocked") {
					var run taskExecution
					data, _ := json.Marshal(record["execution"])
					if json.Unmarshal(data, &run) == nil {
						row.Issue = stalledIssue(record, run)
					}
				}
				if watch := coordinationMap(main, "persist"); parent == "" && watch != nil {
					row.Persist = map[string]any{"details": watch["details"]}
					for _, field := range []string{"mode", "state", "generation", "goal"} {
						row.Persist[field] = coordinationString(watch, field)
					}
				}
				if row.CreatedAt == "" {
					row.CreatedAt = coordinationString(record, "assigned_at")
				}
				k := team + "\x00" + node.TaskID
				if pos, ok := positions[k]; ok {
					tasks[pos] = row
				} else {
					positions[k] = len(tasks)
					tasks = append(tasks, row)
				}
			}
			add(main, "")
			nodes, _ := main["tasks"].([]any)
			for _, item := range nodes {
				node, _ := item.(map[string]any)
				childID := coordinationString(node, "task_id")
				if !isSafeTaskID(childID) {
					// Skip a malformed plan node instead of failing the
					// whole index for every team.
					continue
				}
				merged := map[string]any{}
				for k, v := range node {
					merged[k] = v
				}
				if execution := records[childID]; execution != nil {
					// Only merge an execution record that actually belongs
					// to this main task. A foreign/legacy record (e.g. an
					// execution rewritten by a correction) must not fail
					// the whole index: fall back to the plan projection.
					if coordinationString(execution, "main_task_id") == id {
						for k, v := range execution {
							merged[k] = v
						}
					}
				}
				// Revisions update plan edges without rewriting existing execution
				// records. Keep live execution state, but display the current DAG.
				if dependencies, present := node["depends_on"]; present {
					merged["depends_on"] = dependencies
				}
				add(merged, id)
			}
		}
	}
	return tasks, nil
}
