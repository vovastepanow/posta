package posta

import (
	"context"
	"encoding/json"
	"os"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// GuestProfile includes expired guests; legacy anonymous profiles are not guests.
func (a *App) GuestProfile(ctx context.Context, uid string) bool {
	var guest bool
	_ = a.DB.Pool.QueryRow(ctx, `SELECT guest_expires_at>0 AND login IS NULL AND telegram_id IS NULL AND vk_id IS NULL FROM users WHERE id=$1`, uid).Scan(&guest)
	return guest
}

func (a *App) GuestActive(ctx context.Context, uid string) bool {
	var guest bool
	_ = a.DB.Pool.QueryRow(ctx, `SELECT guest_expires_at>$2 AND login IS NULL AND telegram_id IS NULL AND vk_id IS NULL FROM users WHERE id=$1`, uid, now()).Scan(&guest)
	return guest
}

// GuestBudget reserves both limits in one serialized transaction.
func (a *App) GuestBudget(ctx context.Context, kind, individual string, perHour, totalHour int) error {
	prefix := "guest:" + kind + ":"
	return a.DB.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, prefix); err != nil { return err }
		var local, global int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE key=$1),count(*) FILTER (WHERE key=$2)
			FROM login_failures WHERE key IN ($1,$2) AND at>$3`, prefix+individual, prefix+"global", now()-3600).Scan(&local,&global); err != nil { return err }
		if local >= perHour || global >= totalHour {
			return &Error{Status:429, Msg:"Лимит гостевого режима. Войдите или попробуйте позже."}
		}
		_, err := tx.Exec(ctx, `INSERT INTO login_failures(key,at) VALUES ($1,$3),($2,$3)`, prefix+individual, prefix+"global", now())
		return err
	})
}

func (a *App) GuestStart(ctx context.Context, ip string) (string,error) {
	if err := a.GuestBudget(ctx,"start",ip,4,120); err != nil { return "",err }
	uid,token := randHex(16),randHex(32)
	err := a.DB.Tx(ctx, func(tx pgx.Tx) error {
		if _,err := tx.Exec(ctx,`INSERT INTO users(id,created_at,last_seen,guest_expires_at) VALUES($1,$2,$2,$3)`,uid,now(),now()+86400); err != nil { return err }
		_,err := tx.Exec(ctx,`INSERT INTO sessions(token_hash,user_id,created_at,last_seen) VALUES($1,$2,$3,$3)`,sha256Hex(token),uid,now())
		return err
	})
	if err != nil {return "",err}
	return token,nil
}

// Expired guests only; never delete existing accounts or owners.
func (a *App) guestGC(ctx context.Context) {
	rows,err := a.DB.Pool.Query(ctx,`SELECT id FROM users WHERE guest_expires_at>0 AND guest_expires_at<$1 AND login IS NULL AND telegram_id IS NULL AND vk_id IS NULL LIMIT 500`,now())
	if err != nil {return}
	var ids []string
	for rows.Next(){var id string;if rows.Scan(&id)==nil{ids=append(ids,id)}}
	rows.Close()
	for _,id := range ids {
		if a.IsOwner(ctx,id){continue}
		a.StopParser(id)
		tag,err := a.DB.Pool.Exec(ctx,`DELETE FROM users WHERE id=$1 AND guest_expires_at>0 AND guest_expires_at<$2 AND login IS NULL AND telegram_id IS NULL AND vk_id IS NULL`,id,now())
		if err==nil && tag.RowsAffected()==1{_ = os.RemoveAll(a.UserDir(id))}
	}
	_,_ = a.DB.Pool.Exec(ctx,`DELETE FROM login_failures WHERE at<$1 AND key LIKE 'guest:%'`,now()-86400)
}

// OwnerCreate is local CLI only. User and role are created atomically.
func (a *App) OwnerCreate(ctx context.Context, login string)(string,string,error){
	login,err:=CredentialsLoginNormalize(login)
	if err!=nil{return "","",err}
	password,uid:=randHex(20),randHex(16)
	hash,err:=bcrypt.GenerateFromPassword([]byte(password),bcrypt.DefaultCost)
	if err!=nil{return "","",err}
	err=a.DB.Tx(ctx,func(tx pgx.Tx)error{
		tag,err:=tx.Exec(ctx,`INSERT INTO users(id,created_at,last_seen,login,password_hash) VALUES($1,$2,$2,$3,$4) ON CONFLICT(login) DO NOTHING`,uid,now(),login,string(hash))
		if err!=nil{return err}
		if tag.RowsAffected()!=1{return Conflict("Логин уже занят. Используйте owner для существующего профиля.")}
		if _,err=tx.Exec(ctx,`INSERT INTO kv(key,value,expires_at) VALUES('admin:owners','[]'::jsonb,0) ON CONFLICT(key) DO NOTHING`);err!=nil{return err}
		var raw []byte
		if err=tx.QueryRow(ctx,`SELECT value FROM kv WHERE key='admin:owners' FOR UPDATE`).Scan(&raw);err!=nil{return err}
		var owners []string
		if err=json.Unmarshal(raw,&owners);err!=nil{return err}
		owners=append(owners,uid)
		value,err:=json.Marshal(owners)
		if err!=nil{return err}
		_,err=tx.Exec(ctx,`UPDATE kv SET value=$1::jsonb,expires_at=0,updated_at=now() WHERE key='admin:owners'`,string(value))
		return err
	})
	if err!=nil{return "","",err}
	return login,password,nil
}
