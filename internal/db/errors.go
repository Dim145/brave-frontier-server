package db

// Errors: the exceptions the C++ throws around the database.
//
//   - *Error: drogon::orm::DrogonDbException and its derived classes (SqlError,
//     UniqueViolation…, TransactionRollback, RangeError). Error() returns
//     what(), that is sqlite3_errmsg for a SQLite error: it is what the C++
//     writes with ex.base().what().
//   - *ConvError: std::invalid_argument / std::out_of_range thrown by
//     as<T>() (std::stoi…). Error() returns libstdc++'s what(): "stoi"…
//   - the std::invalid_argument / std::runtime_error errors of
//     DatabaseInterface and InterfaceResult (ErrInvalidCall…).
//
// The getters of Row and Field do not return an error: like as<T>(), which
// throws an exception, they panic with *ConvError or *Error (unknown
// column). Recover turns this panic into an error.

import "errors"

// ErrorKind is the drogon::orm exception class.
type ErrorKind int

const (
	KindSqlError                     ErrorKind = iota // SqlError
	KindUniqueViolation                               // SQLITE_CONSTRAINT_PRIMARYKEY, _UNIQUE
	KindNotNullViolation                              // SQLITE_CONSTRAINT_NOTNULL
	KindForeignKeyViolation                           // SQLITE_CONSTRAINT_FOREIGNKEY
	KindCheckViolation                                // SQLITE_CONSTRAINT_CHECK
	KindIntegrityConstraintViolation                  // SQLITE_CONSTRAINT (others)
	KindDataException                                 // SQLITE_MISMATCH
	KindInsufficientPrivilege                         // SQLITE_PERM, SQLITE_AUTH
	KindOutOfMemory                                   // SQLITE_NOMEM
	KindDiskFull                                      // SQLITE_FULL
	KindTransactionRollback                           // query on a rolled-back transaction
	KindRangeError                                    // unknown column
	KindBrokenConnection                              // cannot open, database closed
)

var kindNames = [...]string{
	"SqlError", "UniqueViolation", "NotNullViolation", "ForeignKeyViolation",
	"CheckViolation", "IntegrityConstraintViolation", "DataException",
	"InsufficientPrivilege", "OutOfMemory", "DiskFull", "TransactionRollback",
	"RangeError", "BrokenConnection",
}

func (k ErrorKind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "DrogonDbException"
}

// Error is a drogon::orm::DrogonDbException exception.
type Error struct {
	Kind         ErrorKind
	Msg          string // what()
	SQL          string // query(): the query at fault
	Code         int    // errcode(): base SQLite code
	ExtendedCode int    // extendedErrcode(): extended SQLite code
	SQLState     string // SQLSTATE code (PostgreSQL engine only)
}

func (e *Error) Error() string { return e.Msg }

// errTransactionRolledBack is drogon's TransactionRollback, thrown by any
// query on a transaction already rolled back.
func errTransactionRolledBack() *Error {
	return &Error{Kind: KindTransactionRollback, Msg: "The transaction has been rolled back"}
}

// ConvError is the exception thrown by as<T>() when the text does not convert:
// std::invalid_argument (no digit) or std::out_of_range.
type ConvError struct {
	Func       string // stoi, stol, stoul, stod, stof: libstdc++'s what()
	Value      string // converted text
	Column     string // column read
	OutOfRange bool   // std::out_of_range rather than std::invalid_argument
}

func (e *ConvError) Error() string { return e.Func }

// Standard C++ exceptions of gimuserver/db, same messages.
var (
	// ErrInvalidCall: DatabaseInterface::validate (std::invalid_argument).
	ErrInvalidCall = errors.New("Invalid database interface call")
	// ErrEmptyInList: LookupIn without a value (std::invalid_argument).
	ErrEmptyInList = errors.New("Empty IN list for database lookup")
	// ErrValueLessCell: cell without a value to bind (std::invalid_argument).
	ErrValueLessCell = errors.New("Cannot bind value-less database cell")
	// ErrUpsertWithoutConflict: upsert without a conflict target (std::invalid_argument).
	ErrUpsertWithoutConflict = errors.New("Upsert requires a conflict target")
	// ErrNoRows: InterfaceResult::nonEmpty (std::runtime_error).
	ErrNoRows = errors.New("Database operation affected no rows")
	// ErrTxDone: transaction already committed (in C++ the object no longer exists).
	ErrTxDone = errors.New("db: transaction already committed")
	// ErrClosed: database closed.
	ErrClosed = errors.New("db: database closed")
)

// Recover, called by defer, turns a panic of a getter (*ConvError,
// *Error) into an error, like a catch (const std::exception&):
//
//	func lire(row db.Row) (v int32, err error) {
//		defer db.Recover(&err)
//		return row.Int32("level"), nil
//	}
//
// Any other panic continues.
func Recover(err *error) {
	if r := recover(); r != nil {
		switch e := r.(type) {
		case *ConvError:
			*err = e
		case *Error:
			*err = e
		default:
			panic(r)
		}
	}
}
