package extra

import (
	"errors"
	"math"
	"strings"
	"testing"
)

type dummyData struct {
	Foo         string `json:"foo"`
	validateErr error
}

func (d dummyData) RequiredFields() []string { return []string{"foo"} }
func (d dummyData) IndexedFields() []string  { return []string{"foo"} }
func (d dummyData) GetBrief() Data          { return d }
func (d dummyData) Validate() error         { return d.validateErr }

type badMarshalData struct{}

func (badMarshalData) RequiredFields() []string { return nil }
func (badMarshalData) IndexedFields() []string  { return nil }
func (badMarshalData) GetBrief() Data          { return nil }
func (badMarshalData) Validate() error         { return nil }
func (badMarshalData) MarshalJSON() ([]byte, error) {
	return nil, errors.New("simulated marshal error")
}

type nonObjectData []int

func (nonObjectData) RequiredFields() []string { return nil }
func (nonObjectData) IndexedFields() []string  { return nil }
func (nonObjectData) GetBrief() Data          { return nil }
func (nonObjectData) Validate() error         { return nil }

type unmarshalFailData struct {
	Number int `json:"number"`
}

func (unmarshalFailData) RequiredFields() []string { return nil }
func (unmarshalFailData) IndexedFields() []string  { return nil }
func (unmarshalFailData) GetBrief() Data          { return nil }
func (unmarshalFailData) Validate() error         { return nil }

func TestNoExtra(t *testing.T) {
	var n noExtra
	if n.RequiredFields() != nil {
		t.Fatal("expected nil RequiredFields")
	}
	if n.IndexedFields() != nil {
		t.Fatal("expected nil IndexedFields")
	}
	if n.GetBrief() != nil {
		t.Fatal("expected nil GetBrief")
	}
	if err := n.Validate(); err != nil {
		t.Fatalf("expected nil Validate, got: %v", err)
	}
}

func TestFactories(t *testing.T) {
	// Not registered
	unknown := NewExtraData(Type("unknown"))
	if _, ok := unknown.(*noExtra); !ok {
		t.Fatalf("expected *noExtra, got: %T", unknown)
	}

	// Register factory
	RegisterFactory(Type("dummy"), func() Data {
		return &dummyData{Foo: "bar"}
	})
	reg := NewExtraData(Type("dummy"))
	if d, ok := reg.(*dummyData); !ok || d.Foo != "bar" {
		t.Fatalf("expected *dummyData with foo=bar, got: %+v", reg)
	}
}

func TestWithExtraField_SetExtra(t *testing.T) {
	var f WithExtraField

	// Empty extraType
	if err := f.SetExtra("", nil); err == nil {
		t.Fatal("expected error on empty extraType")
	}

	// Nil extraData
	if err := f.SetExtra(Type("foo"), nil); err != nil {
		t.Fatalf("unexpected error on nil extraData: %v", err)
	}
	if f.Extra == nil {
		t.Fatal("expected non-nil empty Extra map")
	}

	// Marshal error
	if err := f.SetExtra(Type("foo"), badMarshalData{}); err == nil {
		t.Fatal("expected marshal error")
	}

	// Unmarshal error (marshaled to JSON array instead of object)
	if err := f.SetExtra(Type("foo"), nonObjectData{1, 2, 3}); err == nil {
		t.Fatal("expected unmarshal error for non-object JSON")
	}

	// Empty object results in nil Extra
	type emptyObj struct{}
	if err := f.SetExtra(Type("foo"), dummyData{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// dummyData has Foo: "" which serializes to {"foo":""}, so len(Extra) > 0
	if f.Extra == nil {
		t.Fatal("expected non-nil Extra for dummyData")
	}

	// Now test len(Extra) == 0 -> Extra becomes nil
	RegisterFactory(Type("none"), func() Data { return new(noExtra) })
	var fEmpty WithExtraField
	if err := fEmpty.SetExtra(Type("none"), noExtra{}); err != nil {
		t.Fatalf("unexpected error on noExtra: %v", err)
	}
	if fEmpty.Extra != nil {
		t.Fatalf("expected nil Extra when empty object, got: %+v", fEmpty.Extra)
	}
}

func TestWithExtraField_GetExtraData(t *testing.T) {
	// extraData cached
	f := WithExtraField{
		ExtraType: Type("dummy"),
		extraData: &dummyData{Foo: "cached"},
	}
	d, err := f.GetExtraData()
	if err != nil || d.(*dummyData).Foo != "cached" {
		t.Fatalf("unexpected GetExtraData: %v, %v", d, err)
	}

	// extraData nil, len(Extra) == 0
	f2 := WithExtraField{
		ExtraType: Type("dummy"),
	}
	d2, err := f2.GetExtraData()
	if err != nil || d2.(*dummyData).Foo != "bar" {
		t.Fatalf("unexpected GetExtraData with empty Extra: %v, %v", d2, err)
	}

	// Extra populated, roundtrip unmarshal
	f3 := WithExtraField{
		ExtraType: Type("dummy"),
		Extra:     map[string]any{"foo": "from-extra"},
	}
	d3, err := f3.GetExtraData()
	if err != nil || d3.(*dummyData).Foo != "from-extra" {
		t.Fatalf("unexpected GetExtraData with populated Extra: %v, %v", d3, err)
	}

	// json.Marshal(v.Extra) error: unsupported value like NaN
	f4 := WithExtraField{
		ExtraType: Type("dummy"),
		Extra:     map[string]any{"invalid": math.NaN()},
	}
	if _, err := f4.GetExtraData(); err == nil {
		t.Fatal("expected error on NaN in Extra")
	}

	// json.Unmarshal(b, &v.extraData) error
	RegisterFactory(Type("unmarshal-fail"), func() Data {
		return &unmarshalFailData{}
	})
	f5 := WithExtraField{
		ExtraType: Type("unmarshal-fail"),
		Extra:     map[string]any{"number": "not-a-number"},
	}
	if _, err := f5.GetExtraData(); err == nil {
		t.Fatal("expected unmarshal error when string passed to int field")
	}
}

func TestWithExtraField_Validate(t *testing.T) {
	// Missing extraType
	f := WithExtraField{}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "extraType") {
		t.Fatalf("expected missing extraType error, got: %v", err)
	}

	// Missing extraData (Extra == nil)
	f.ExtraType = Type("dummy")
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "extraData") {
		t.Fatalf("expected missing extraData error, got: %v", err)
	}

	// GetExtraData fails
	f.Extra = map[string]any{"invalid": math.NaN()}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "failed to get extraData") {
		t.Fatalf("expected failed to get extraData error, got: %v", err)
	}

	// extra.Validate() fails
	f.Extra = map[string]any{"foo": "bar"}
	f.extraData = &dummyData{validateErr: errors.New("dummy invalid")}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "dummy invalid") {
		t.Fatalf("expected dummy invalid error, got: %v", err)
	}

	// Valid
	f.extraData = &dummyData{Foo: "bar"}
	if err := f.Validate(); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
}
