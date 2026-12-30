package contract

import "context"

// A tab belongs to one isolated window. IDs have no meaning across windows.
type Tab struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
}

type TabEngine interface {
	Tabs(context.Context) ([]Tab, error)
	NewTab(context.Context, string, string) (Page, error)
	SwitchTab(context.Context, string, string) (Page, error)
	CloseTab(context.Context, string) (Page, error)
}
