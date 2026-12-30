package transaction

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	skindata "github.com/dearsprout/sprout/internal/features/skins/contract"
)

func skinReference(ctx context.Context, tx *common.Tx, workID string) (*chatdata.Card, error) {
	var card skindata.Card
	err := tx.QueryRowContext(ctx, `SELECT payload_json FROM work_records WHERE work_id=? AND domain='skin'`, workID).Scan(common.JsonInto(&card))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &chatdata.Card{Kind: "skin", ID: card.SkinID, Title: card.Name, Card: &card}, nil
}
