package posta

import (
 "context"
 "errors"
 "strconv"

 "github.com/jackc/pgx/v5"
)

// CompleteSocialLogin accepts only identities verified by a provider callback.
// New identities upgrade the browser profile atomically; existing identities
// never import data or credentials from an unrelated anonymous profile.
func (a *App) CompleteSocialLogin(ctx context.Context, uid, sid, provider, id, name, username string) (string,error) {
 if !IsValidUserID(uid) || sid=="" || a.SessionUser(ctx,sid)!=uid { return "", Bad("Сессия входа истекла.") }
 var column string
 switch provider {
 case "telegram": column="telegram_id"
 case "vk": column="vk_id"
 default: return "", Bad("Неизвестный способ входа.")
 }
 num,err:=strconv.ParseInt(id,10,64)
 if err!=nil || num<=0 { return "",Bad("Некорректный ID.") }
 var identity any=id
 if provider=="telegram" { identity=num }
 isOwner:=a.IsOwner(ctx,uid)
 registration:=a.TBool("registration")
 token:=randHex(32)
 err=a.DB.Tx(ctx,func(tx pgx.Tx)error{
  if _,err:=tx.Exec(ctx,`SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,provider+":"+id);err!=nil{return err}
  var identified bool
  if err:=tx.QueryRow(ctx,`SELECT login IS NOT NULL OR telegram_id IS NOT NULL OR vk_id IS NOT NULL FROM users WHERE id=$1 FOR UPDATE`,uid).Scan(&identified);err!=nil{return err}
  var active bool
  if err:=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash=$1 AND user_id=$2)`,sha256Hex(sid),uid).Scan(&active);err!=nil{return err}
  if !active{return Bad("Сессия входа истекла.")}
  var owner string
  err:=tx.QueryRow(ctx,"SELECT id FROM users WHERE "+column+"=$1",identity).Scan(&owner)
  if err!=nil && !errors.Is(err,pgx.ErrNoRows){return err}
  if owner!="" && owner!=uid && (identified || isOwner){return Conflict("Этот аккаунт уже привязан к другому профилю.")}
  if owner=="" {
   if !identified && (!registration || isOwner){return Bad("Регистрация отключена.")}
   var tagErr error
   if provider=="telegram" {
    tag,err:=tx.Exec(ctx,`UPDATE users SET telegram_id=$1,tg_username=$2,tg_name=$3,guest_expires_at=0 WHERE id=$4 AND (telegram_id IS NULL OR telegram_id=$1)`,identity,username,name,uid)
    tagErr=err;if err==nil&&tag.RowsAffected()!=1{return Conflict("Telegram уже привязан.")}
   }else{
    tag,err:=tx.Exec(ctx,`UPDATE users SET vk_id=$1,guest_expires_at=0 WHERE id=$2 AND (vk_id IS NULL OR vk_id=$1)`,identity,uid)
    tagErr=err;if err==nil&&tag.RowsAffected()!=1{return Conflict("VK уже привязан.")}
   }
   if tagErr!=nil{return tagErr}
   owner=uid
  }
  if !identified && owner==uid {
   if _,err:=tx.Exec(ctx,`DELETE FROM sessions WHERE user_id=$1`,uid);err!=nil{return err}
  }else{
   if _,err:=tx.Exec(ctx,`DELETE FROM sessions WHERE user_id=$1 AND token_hash=$2`,uid,sha256Hex(sid));err!=nil{return err}
  }
  _,err=tx.Exec(ctx,`INSERT INTO sessions(token_hash,user_id,created_at,last_seen) VALUES($1,$2,$3,$3)`,sha256Hex(token),owner,now())
  return err
 })
 if err!=nil{return "",err}
 a.StopParser(uid)
 return token,nil
}
