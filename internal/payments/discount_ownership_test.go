package payments

import (
 "testing"
 "github.com/google/uuid"
)

func TestDiscountAvailableToUser(t *testing.T) {
 owner:=uuid.New()
 other:=uuid.New()
 for _,tc:=range []struct{name string;assigned *uuid.UUID;user uuid.UUID;want bool}{
 {"public",nil,other,true},
 {"owner",&owner,owner,true},
 {"other user",&owner,other,false},
 {"missing identity",&owner,uuid.Nil,false},
 } {
 t.Run(tc.name,func(t *testing.T){
 if got:=discountAvailableToUser(tc.assigned,tc.user);got!=tc.want {t.Fatalf("got %v, want %v",got,tc.want)}
 })
 }
}
