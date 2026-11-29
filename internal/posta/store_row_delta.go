package posta

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// A pool/history snapshot is a multiset: identical records can have
// different row IDs. Consume them in existing order and keep unchanged
// database rows instead of deleting and reinserting them.
type storedRowDelta[K comparable] struct {
	stored    map[K][]storedPoolRow
	movedIDs  []int64
	positions []int32
	inserted  [][]any
}

func (d *storedRowDelta[K]) keep(key K, position int) bool {
	available := d.stored[key]
	if len(available) == 0 {
		return false
	}
	row := available[0]
	d.stored[key] = available[1:]
	if row.position != int32(position) {
		d.movedIDs = append(d.movedIDs, row.id)
		d.positions = append(d.positions, int32(position))
	}
	return true
}

func (d *storedRowDelta[K]) removedIDs() []int64 {
	var ids []int64
	for _, remaining := range d.stored {
		for _, row := range remaining {
			ids = append(ids, row.id)
		}
	}
	return ids
}

func (d *storedRowDelta[K]) write(ctx context.Context, tx pgx.Tx, uid, table string, columns []string) error {
	name := pgx.Identifier{table}
	sqlName := name.Sanitize()
	if removed := d.removedIDs(); len(removed) > 0 {
		if _, err := tx.Exec(ctx, "DELETE FROM "+sqlName+" WHERE user_id=$1 AND id=ANY($2::bigint[])", uid, removed); err != nil {
			return err
		}
	}
	if len(d.movedIDs) > 0 {
		if _, err := tx.Exec(ctx, "UPDATE "+sqlName+" AS r SET position=m.position FROM unnest($2::bigint[],$3::integer[]) AS m(id,position) WHERE r.user_id=$1 AND r.id=m.id", uid, d.movedIDs, d.positions); err != nil {
			return err
		}
	}
	if len(d.inserted) > 0 {
		_, err := tx.CopyFrom(ctx, name, columns, pgx.CopyFromRows(d.inserted))
		return err
	}
	return nil
}
