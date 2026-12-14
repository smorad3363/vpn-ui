package database

import (
	"path/filepath"
	"testing"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestDeliveryRouteMigrationIsAdditive(t *testing.T) {
	if err:=InitDB(filepath.Join(t.TempDir(),"routes.db"));err!=nil { t.Fatal(err) }
	if err:=db.Migrator().DropTable(&model.DeliveryBinding{});err!=nil { t.Fatal(err) }
	for _,q:=range []string{
		"CREATE TABLE delivery_bindings (id INTEGER PRIMARY KEY, actor_id INTEGER, inbound_id INTEGER, bot_id INTEGER, host TEXT, transport TEXT, revision TEXT, disabled NUMERIC)",
		"CREATE UNIQUE INDEX delivery_actor_inbound ON delivery_bindings(actor_id,inbound_id)",
		"INSERT INTO delivery_bindings VALUES (7,1,1,100,'','tcp','rev',0)",
	} { if err:=db.Exec(q).Error;err!=nil { t.Fatal(err) } }
	if err:=migrateDeliveryRoutes();err!=nil { t.Fatal(err) }
	var b model.DeliveryBinding
	if err:=db.First(&b,7).Error;err!=nil || b.Revision!="rev" || b.Disabled { t.Fatalf("migration failed: %+v %v",b,err) }
	if err:=db.Model(&b).Update("domain","javaher.example").Error;err!=nil { t.Fatal(err) }
	if err:=db.Create(&model.DeliveryBinding{ActorID:1,InboundID:1,BotID:200,Domain:"umbrella.example"}).Error;err!=nil { t.Fatal(err) }
	if err:=migrateDeliveryRoutes();err!=nil { t.Fatal(err) }
	var old,newCount int64
	if err:=db.Table("delivery_bindings").Count(&old).Error;err!=nil || old!=1 { t.Fatalf("legacy table modified: %d %v",old,err) }
	if err:=db.Model(&model.DeliveryBinding{}).Count(&newCount).Error;err!=nil || newCount!=2 { t.Fatalf("route rows: %d %v",newCount,err) }
	if !db.Migrator().HasIndex("delivery_bindings","delivery_actor_inbound") { t.Fatal("legacy index lost") }
}
