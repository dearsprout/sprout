// Package api defines the public values of the permissions feature.
package api

import (
	source "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Approval = source.Approval
type ApprovalList = source.ApprovalList
type BrowserGrantList = source.BrowserGrantList
type Category = source.Category

const (
	Connectors = source.Connectors
	Exec       = source.Exec
)

type Decision = source.Decision
type DefaultsChange = source.DefaultsChange
type Entry = source.Entry
type Group = source.Group
type Inventory = source.Inventory
type RuleChange = source.RuleChange
type Snapshot = source.Snapshot

func ValidDecision(value string) bool { return source.ValidDecision(value) }
