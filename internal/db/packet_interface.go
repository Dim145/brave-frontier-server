package db

// Port of gimuserver/db/PacketInterface.hpp: reading, updating and
// inserting packets (structures generated in internal/packets) according to
// the schema of PacketInterfaceSchemas.hpp.
//
// In C++, each field of the schema points to a member (&UserUnitInfo::unit_id).
// Here, the schema names the member by its KDL name, and reflection finds the
// Go field by its tag `kdl:"unit_id"`. The Go type of the field decides the
// conversion, like the type of the C++ member:
//
//	int32  : bound as int32_t, read by as<int32_t>  (std::stoi)
//	uint32 : bound as uint32_t (reinterpreted as int32), read by as<uint32_t>
//	int64  : as<int64_t>    uint64 : as<uint64_t>
//	string : as<std::string>       bool : bound 0/1, read by as<bool>
//
// Named types (type X int32) follow their underlying type.
//
//	units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, tx,
//		"user_units", db.Lookup("user_id", userID))

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// Ops is the set of operations a field of the schema takes part in.
type Ops struct {
	Read, Update, Insert bool
}

// PacketField is a field of the schema, member of the packet and SQL column.
type PacketField struct {
	Member string // KDL name of the member (kdl tag)
	Name   Key    // SQL column
	Ops    Ops
}

// PacketInterfaceFor is db::PacketInterfaceFor<Packet>. P must have a schema
// in packetSchemas, under the name of its type.
type PacketInterfaceFor[P any] struct{}

// Read reads packets (PacketInterfaceFor::read): the fields marked Read
// become the columns of the SELECT; cells adds the predicates. Each
// packet starts from its zero value, receives its columns then goes through the
// PacketReadHook of its type.
func (PacketInterfaceFor[P]) Read(ctx context.Context, d Database, table string, cells ...Cell) (out InterfaceResult[[]P], err error) {
	fields, err := schemaFor[P](func(o Ops) bool { return o.Read })
	if err != nil {
		return out, err
	}
	var zero P
	rows, err := DatabaseInterface.Read(ctx, d, table, mergeCells(fields, reflect.ValueOf(&zero).Elem(), cells)...)
	if err != nil {
		return out, err
	}
	// An impossible conversion (as<T> that throws) comes back as an error.
	defer Recover(&err)
	hook := readHook[P]()
	packets := make([]P, 0, rows.Data.Len())
	for _, row := range rows.Data.Rows() {
		var packet P
		pv := reflect.ValueOf(&packet).Elem()
		for _, f := range fields {
			f.set(pv.FieldByIndex(f.index), row.Field(f.Name))
		}
		if hook != nil {
			hook(&packet)
		}
		packets = append(packets, packet)
	}
	return InterfaceResult[[]P]{Data: packets, Affected: rows.Affected}, nil
}

// Update modifies rows from a packet (PacketInterfaceFor::update):
// the fields marked Update become the SET; cells adds the predicates
// (or other columns).
func (PacketInterfaceFor[P]) Update(ctx context.Context, d Database, table string, packet P, cells ...Cell) (InterfaceResult[struct{}], error) {
	fields, err := schemaFor[P](func(o Ops) bool { return o.Update })
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	return DatabaseInterface.Update(ctx, d, table, mergeCells(fields, reflect.ValueOf(&packet).Elem(), cells)...)
}

// Insert inserts a row from a packet (PacketInterfaceFor::insert):
// the fields marked Insert become the values; cells adds other
// columns.
func (PacketInterfaceFor[P]) Insert(ctx context.Context, d Database, table string, packet P, cells ...Cell) (InterfaceResult[Result], error) {
	fields, err := schemaFor[P](func(o Ops) bool { return o.Insert })
	if err != nil {
		return InterfaceResult[Result]{}, err
	}
	return DatabaseInterface.Insert(ctx, d, table, mergeCells(fields, reflect.ValueOf(&packet).Elem(), cells)...)
}

// mergeCells returns the fields of the schema as Data cells (values taken from
// the packet), then the caller's cells, in that order.
func mergeCells(fields []boundField, pv reflect.Value, cells Cells) Cells {
	out := make(Cells, 0, len(fields)+len(cells))
	for _, f := range fields {
		out = append(out, Cell{Use: UseData, Name: f.Name, Value: f.get(pv.FieldByIndex(f.index))})
	}
	return append(out, cells...)
}

// RegisterPacketReadHook declares the PacketReadHook<P>: called on each
// packet that Read builds, after its columns. In C++ it is a
// specialization (UserUnitInfo: gme/common/ExtraSkills.cpp); here, gme
// registers it at startup.
func RegisterPacketReadHook[P any](hook func(*P)) {
	readHooks.Store(reflect.TypeFor[P](), hook)
}

var readHooks sync.Map // reflect.Type -> func(*P)

func readHook[P any]() func(*P) {
	if h, ok := readHooks.Load(reflect.TypeFor[P]()); ok {
		return h.(func(*P))
	}
	return nil
}

// boundField is a field of the schema linked to the Go field of the packet.
type boundField struct {
	PacketField
	index []int
	kind  reflect.Kind
}

// get reads the field as a value of the C++ variant (Value).
func (f boundField) get(v reflect.Value) Value {
	switch f.kind {
	case reflect.Int32:
		return int32(v.Int())
	case reflect.Uint32:
		return uint32(v.Uint())
	case reflect.Int64:
		return v.Int()
	case reflect.Uint64:
		return v.Uint()
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return v.Bool()
	}
	panic("db: field type not checked")
}

// set writes the column into the field: row[key].as<T>() with T the type of the
// member.
func (f boundField) set(v reflect.Value, field Field) {
	switch f.kind {
	case reflect.Int32:
		v.SetInt(int64(field.Int32()))
	case reflect.Uint32:
		v.SetUint(uint64(field.Uint32()))
	case reflect.Int64:
		v.SetInt(field.Int64())
	case reflect.Uint64:
		v.SetUint(field.Uint64())
	case reflect.String:
		v.SetString(field.String())
	case reflect.Bool:
		v.SetBool(field.Bool())
	}
}

// schemas holds, per packet type, the fields of the schema linked to the Go type.
var schemas sync.Map // reflect.Type -> []boundField

// schemaFor returns the fields of the schema of P kept by keep, in the order
// of the schema (fields() filtered by ops).
func schemaFor[P any](keep func(Ops) bool) ([]boundField, error) {
	t := reflect.TypeFor[P]()
	all, ok := schemas.Load(t)
	if !ok {
		bound, err := bindSchema(t)
		if err != nil {
			return nil, err
		}
		all, _ = schemas.LoadOrStore(t, bound)
	}
	var out []boundField
	for _, f := range all.([]boundField) {
		if keep(f.Ops) {
			out = append(out, f)
		}
	}
	return out, nil
}

// bindSchema links the schema of the type t (packetSchemas[t.Name()]) to its
// Go fields, by the kdl tag.
func bindSchema(t reflect.Type) ([]boundField, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("db: PacketInterfaceFor[%s]: not a struct", t)
	}
	schema, ok := packetSchemas[t.Name()]
	if !ok {
		return nil, fmt.Errorf("db: PacketInterfaceFor[%s]: no schema (PacketInterfaceSchemas)", t)
	}
	members := map[string]reflect.StructField{}
	for _, sf := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(sf.Tag.Get("kdl"), ",")
		if name == "" || !sf.IsExported() {
			continue
		}
		if _, dup := members[name]; !dup {
			members[name] = sf
		}
	}
	bound := make([]boundField, 0, len(schema))
	for _, pf := range schema {
		sf, ok := members[pf.Member]
		if !ok {
			return nil, fmt.Errorf("db: PacketInterfaceFor[%s]: no field with tag kdl:%q", t, pf.Member)
		}
		switch k := sf.Type.Kind(); k {
		case reflect.Int32, reflect.Uint32, reflect.Int64, reflect.Uint64, reflect.String, reflect.Bool:
			bound = append(bound, boundField{PacketField: pf, index: sf.Index, kind: k})
		default:
			return nil, fmt.Errorf("db: PacketInterfaceFor[%s]: field %s of type %s not supported", t, sf.Name, sf.Type)
		}
	}
	return bound, nil
}
