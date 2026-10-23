package entities

import "testing"

func TestRegister(t *testing.T) {
	e1 := Entity{Name: "test_entity"}
	Register(e1)
	if registered[e1.Name] != e1 {
		t.Fatalf("expected entity to be registered")
	}

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on duplicate entity, got nil")
		}
	}()
	Register(e1)
}
