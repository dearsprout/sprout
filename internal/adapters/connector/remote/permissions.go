package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type packagePermissionMethod struct {
	Key        string   `json:"key"`
	Label      string   `json:"label"`
	Mode       string   `json:"mode"`
	Options    []string `json:"mode_options"`
	Source     string   `json:"mode_source"`
	Restricted bool     `json:"restricted"`
}

type packagePermissionSection struct {
	Label  string `json:"label"`
	Groups []struct {
		Label   string                    `json:"label"`
		Methods []packagePermissionMethod `json:"methods"`
	} `json:"groups"`
}

func (g *Gateway) ReadMethodPermissions(ctx context.Context, id string) (connectorcontract.MethodPermissionSnapshot, error) {
	raw, err := g.Get(ctx, "/"+id+"/permissions", nil)
	if err != nil {
		return connectorcontract.MethodPermissionSnapshot{}, err
	}
	var tree struct {
		Sections    []packagePermissionSection `json:"sections"`
		Permissions struct {
			Sections []packagePermissionSection `json:"sections"`
		} `json:"permissions"`
	}
	if json.Unmarshal(raw, &tree) != nil {
		return connectorcontract.MethodPermissionSnapshot{}, connectorcontract.ErrUnavailable
	}
	if tree.Sections == nil {
		tree.Sections = tree.Permissions.Sections
	}
	if tree.Sections == nil {
		return connectorcontract.MethodPermissionSnapshot{}, connectorcontract.ErrUnavailable
	}
	snapshot := connectorcontract.MethodPermissionSnapshot{Sections: make([]connectorcontract.MethodPermissionSection, 0, len(tree.Sections))}
	seen := map[string]bool{}
	var fingerprint []connectorcontract.MethodPermission
	for _, section := range tree.Sections {
		out := connectorcontract.MethodPermissionSection{Label: section.Label, Groups: make([]connectorcontract.MethodPermissionGroup, 0, len(section.Groups))}
		for _, group := range section.Groups {
			projected := connectorcontract.MethodPermissionGroup{Label: group.Label, Methods: make([]connectorcontract.MethodPermission, 0, len(group.Methods))}
			for _, method := range group.Methods {
				if !manifest.ValidID.MatchString(method.Key) || !manifest.ValidPermission(method.Mode) || seen[method.Key] {
					return connectorcontract.MethodPermissionSnapshot{}, connectorcontract.ErrUnavailable
				}
				seen[method.Key] = true
				row := connectorcontract.MethodPermission{Key: method.Key, Label: method.Label, Mode: method.Mode,
					ModeOptions: []string{}, Restricted: method.Restricted}
				if method.Source == "default" || method.Source == "user_override" {
					row.ModeSource = method.Source
				}
				for _, mode := range method.Options {
					if manifest.ValidPermission(mode) && !slices.Contains(row.ModeOptions, mode) {
						row.ModeOptions = append(row.ModeOptions, mode)
					}
				}
				projected.Methods = append(projected.Methods, row)
				row.Label = ""
				row.ModeOptions = slices.Clone(row.ModeOptions)
				slices.Sort(row.ModeOptions)
				fingerprint = append(fingerprint, row)
			}
			out.Groups = append(out.Groups, projected)
		}
		snapshot.Sections = append(snapshot.Sections, out)
	}
	slices.SortFunc(fingerprint, func(a, b connectorcontract.MethodPermission) int { return strings.Compare(a.Key, b.Key) })
	wire, err := json.Marshal(fingerprint)
	if err != nil {
		return connectorcontract.MethodPermissionSnapshot{}, connectorcontract.ErrUnavailable
	}
	digest := sha256.Sum256(append([]byte(id+"\x00"), wire...))
	snapshot.Revision = hex.EncodeToString(digest[:])
	return snapshot, nil
}

func (g *Gateway) WriteMethodPermissions(ctx context.Context, id, method, body string) error {
	response, err := g.send(ctx, method, "/permissions/connectors/"+id, nil, body)
	if err != nil {
		return connectorcontract.ErrPermissionWriteUnknown
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusForbidden, http.StatusUnauthorized:
		return connectorcontract.ErrPermissionDenied
	case http.StatusConflict, http.StatusPreconditionFailed:
		return connectorcontract.ErrPermissionConflict
	case http.StatusOK:
	default:
		return connectorcontract.ErrPermissionWriteUnknown
	}
	raw, err := readJSON(response.Body)
	if err != nil {
		return connectorcontract.ErrPermissionWriteUnknown
	}
	var reply struct {
		OK          *bool                      `json:"ok"`
		Permissions map[string]json.RawMessage `json:"permissions"`
		Result      struct {
			Permissions map[string]json.RawMessage `json:"permissions"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.OK != nil && !*reply.OK ||
		(reply.Permissions == nil && reply.Result.Permissions == nil) {
		return connectorcontract.ErrPermissionWriteUnknown
	}
	return nil
}
