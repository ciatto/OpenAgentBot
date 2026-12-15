package main

import "encoding/json"

// action is the typed control-plane contract between the planner and execution engine.
// It is never a user-facing message.
type action struct {
	Expression          string                `json:"expression"`
	Action              string                `json:"action"`
	Bot                 Bot                   `json:"bot"`
	Group               Group                 `json:"group"`
	Nickname            string                `json:"nickname"`
	Task                string                `json:"task"`
	Memory              string                `json:"memory"`
	Target              string                `json:"target"`
	MemoryItem          MemoryItem            `json:"memory_item"`
	Skill               Skill                 `json:"skill"`
	Policy              ActionPolicy          `json:"policy"`
	Schedule            Schedule              `json:"schedule"`
	ScheduleID          string                `json:"schedule_id"`
	ScheduleAction      string                `json:"schedule_action"`
	PluginID            string                `json:"plugin_id"`
	Tool                string                `json:"tool"`
	Arguments           json.RawMessage       `json:"arguments"`
	ResultQuery         string                `json:"result_query,omitempty"`
	Tools               []string              `json:"tools,omitempty"`
	PermissionOperation string                `json:"permission_operation,omitempty"`
	AllTools            bool                  `json:"all_tools,omitempty"`
	Catalog             string                `json:"catalog,omitempty"`
	Offset              int                   `json:"offset,omitempty"`
	ExpectedRevision    int64                 `json:"expected_revision,omitempty"`
	Connection          *pluginConnectionSpec `json:"connection,omitempty"`
	SkillImport         *skillImportRequest   `json:"skill_import,omitempty"`
}
