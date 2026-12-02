# dbx

把 Go 结构体映射到数据库表，并在 `database/sql` 之上为它们构建 CRUD 语句的轻量库。

- **零依赖**：仅使用标准库，无 CGO
- **兼容 Go 1.16**：无泛型、无 `any`，可嵌入老项目
- **不持有连接句柄**：`Model` 只存元数据，同一模型可作用于 `*sql.DB`、`*sql.Conn`、`*sql.Tx`
- **多数据库注册表**：按名配置、惰性打开、进程级共享
- **读写分离**：一个句柄自动把读路由到副本、写钉到主库

> 包名 `dbx` 取自 `database/sql` 的 `db` 缩写，避开被 jmoiron/sqlx 垄断的 `sqlx` 命名空间。

## 安装

```go
import "github.com/go-comm/dbx"
```

`go.mod` 中（库尚未发布 tag，`v0.0.0` 为占位）：

```
require github.com/go-comm/dbx v0.0.0
```

## 驱动

dbx 不内置任何驱动：驱动由调用方引入并注册（`database/sql` 的约定），`DBConfig.Driver` 填的正是注册名。常用四种：

| 数据库 | Driver 名 | blank import |
|---|---|---|
| MySQL | `mysql` | `github.com/go-sql-driver/mysql` |
| PostgreSQL | `postgres`（`postgresql`、`pgx` 亦可） | `github.com/lib/pq` 或 `github.com/jackc/pgx/v5/stdlib` |
| SQLite | `sqlite3`（`sqlite` 亦可） | `github.com/mattn/go-sqlite3`（CGO）或 `modernc.org/sqlite`（纯 Go） |
| SQL Server | `sqlserver`（`mssql` 亦可） | `github.com/microsoft/go-mssqldb` |

```go
import (
    _ "github.com/go-sql-driver/mysql"
    _ "github.com/lib/pq"
    _ "modernc.org/sqlite"
)
```

驱动名匹配不区分大小写。库能识别上表四个驱动的 DSN 语法并按地址字段自动拼装（`Host`/`Port`/`Username`/`Password`/`DBName`/`Params`，见"多数据库注册表"一节）；其他驱动直接手填 `DSN`。

## 快速开始

```go
type User struct {
    ID       string
    Username string
    Password string
}

func (u User) PrimaryKey() string { return "id" }
func (u User) TableName() string  { return "t_user" }

var UserModel = dbx.MustModel(new(User))
```

不实现 `Modeler` 也能用：表名退化为结构体名的蛇形命名，主键取 `db:"...,primary"` 标签或名为 `ID` 的字段。

### 查询

```go
var u User
u.ID = "42"

// 主键查询：condition 传 "" 即用 dest 里已有的主键值
err := dbx.GetContext(ctx, db, UserModel, &u, "", "")

// 带条件查询
err = UserModel.GetContext(ctx, db, &u, "", "username=?", "bob")

// 列表：可向 condition 追加 ORDER BY / LIMIT
var users []User
err = UserModel.ListContext(ctx, db, &users, "", "status=1 ORDER BY id DESC LIMIT 20")
```

读入目标不必是模型类型——任何返回列有对应字段的结构体都能接，宽模型配窄视图结构体即可。

### 写入

```go
// 单条或多条，多条合成一条多行 INSERT（单次上限 200 行，超限报错而非分批）
res, err := UserModel.InsertContext(ctx, db, u1, u2)
id, _ := res.LastInsertId()

// 用辅助函数把两步合成一步，结果在出错时不被使用
id, err := dbx.LastInsertId(UserModel.InsertContext(ctx, db, u))

// Postgres 驱动不支持 LastInsertId，取自增主键用裸 SQL + RETURNING：
var id int64
err = dbx.QueryRowContext(ctx, db, &id,
    "INSERT INTO t_user (username) VALUES ($1) RETURNING id", "bob")

// 部分更新：只写点名的列。显式列即使带 omitempty 且为零值也照写，
// 因此它是"清空某字段"的正确入口；主键与 readonly 列会被拒绝而非静默跳过
n, err := UserModel.UpdateColumnsContext(ctx, db, &u, []string{"password"})

// 条目写成 列名=表达式 时，右侧原样拼进 SET（表达式内不能有 ?，绑定值走普通列或 WHERE）
n, err = UserModel.UpdateColumnsContext(ctx, db, &u,
    []string{"username", "version=version+1"}, "id=?", 42)

### 钩子

模型（或嵌入基类）实现 `BeforeCreate` / `BeforeUpdate` 即可自己填 `created_at` / `updated_at`，仓储方法里不再手工赋值：

```go
type Base struct {
    CreatedAt time.Time `db:"created_at"`
    UpdatedAt time.Time `db:"updated_at"`
}
func (b *Base) BeforeCreate(ctx context.Context) error { b.CreatedAt = time.Now().UTC(); return nil }
func (b *Base) BeforeUpdate(ctx context.Context) error { b.UpdatedAt = time.Now().UTC(); return nil }
```

- `BeforeCreate` 在每条记录 INSERT 前运行（列选择之前，钩子填的字段照常进 INSERT）；`BeforeUpdate` 在 `UpdateContext`/`UpdateColumnsContext` 拼 SET 前运行一次
- 钩子返回 error 即中止、不执行 SQL，错误原样返回
- 记录必须传指针——值接收者无法被修改，传值记录会被直接报错
- readonly 字段即使钩子赋值也不写

### NULL 列

可空列用 `NullString` / `NullBool` / `NullInt` / `NullInt32` / `NullInt64` / `NullFloat32` / `NullFloat64` / `NullTime`，直接扫 NULL、干净出 JSON：

```go
type OpLog struct {
    ID     string     `db:"id,primary"`
    Detail NullString `db:"detail"`  // TEXT NULL 扫进 string 会报错，这里不会
    At     NullTime   `db:"at"`
}
```

- **读**：`Scan` 按 `database/sql` 规则接受 string/[]byte/数字/bool，NULL → `Valid=false`
- **写**：零值即 NULL，`omitempty` 天然只跳过 NULL；有值时 `Value()` 返回裸值
- **JSON**：有值出 `"x"`/`42`/`true`，NULL 出 `null`——不像 `sql.NullString` 那样包一层 `{"String":"","Valid":false}`
- `NullInt*` 遇 float 截断、拒绝 bool（避免掩盖类型错配）；`NullInt32` 超出 int32 范围报错而不是截断高位（对应 SQL Server/MySQL 的 INT 列）；`NullFloat32` 对应 REAL/FLOAT 列宽，窄化静默舍入与 SQL 行为一致
- **数组列**：`NullStrings` / `NullInts` / `NullInt64s` 把 JSON 数组存进 TEXT/JSON 列——nil 即 NULL，有值写 `["a","b"]`。它们是命名 slice 而不是带 `Valid` 的结构体，所以 `omitempty` 天然跳过 nil、JSON 也直接出 `null` / `[1,2,3]`，不需要自定义 `MarshalJSON`；非 nil 的空 list 是真·空列表、写 `[]`，与 NULL 不是一回事
- **JSON 钩子**：`NullString` 与三个数组类型走 `JSONer` 接口；默认后端是 `encoding/json` + 手写字符串快路径（`internal/jsonutil`，钉死与 encoding/json 逐字节一致），`dbx.SetJSON(jsonx.StandardAPI)` 可整体换成 jsoniter / goccy / sonic 驱动（dbx 自身仍零依赖）。在 init/main 里设置一次，`SetJSON(nil)` 还原默认。`NullBool` / `NullInt` / `NullInt32` / `NullInt64` 仍直接用字面量与 strconv 生成，不经钩子；`NullFloat32` / `NullFloat64` 走 `internal/jsonutil`（复刻 encoding/json 的浮点编码器，逐字节一致，拒绝 NaN/Inf），同样不经钩子

### 事务

```go
err := dbx.Transact(ctx, db, func(tx *sql.Tx) error {
    if _, err := UserModel.InsertContext(ctx, tx, u); err != nil {
        return err
    }
    _, err := OrderModel.InsertContext(ctx, tx, o)
    return err
})
// 回调返回 nil 即提交，返回 error 或 panic 即回滚
```

`*sql.Tx` 满足 `DB` 接口，所有模型调用原样接受。`Transact` 拒绝以 `*sql.Tx` 作为数据库参数，嵌套事务在编译期即报错。

### 方言

```go
func init() {
    dbx.SetDialect(dbx.DialectPostgres) // 必须在任何 Model 构建之前
}
```

内置四种方言，分别决定引号风格与占位符：

| 方言 | Kind | 引号 | 占位符 |
|------|------|------|--------|
| `DialectMySQL` | `KindMySQL` | 反引号 | `?` |
| `DialectPostgres` | `KindPostgres` | 双引号 | `$1` |
| `DialectSQLite` | `KindSQLite` | 反引号 | `?` |
| `DialectSQLServer` | `KindSQLServer` | 方括号 | `@p1` |

自定义方言是一个普通结构体值，无需注册：

```go
dbx.SetDialect(dbx.DialectConfig{Kind: dbx.KindPostgres, Left: '[', Right: ']'})
```

未调用 `SetDialect` 时默认按 `KindMySQL` 处理语句分支、`?` 占位符、无标识符引号。编号方言下（`$1`、`@p1`），用户传入 condition 中的 `?` 会从已发出列数之后自动重编号，引号字面量内的 `?` 不受影响。

`SetDialect` 只是默认值。需要同一进程同时接几种数据库时，给模型单独指定方言，它不受后续 `SetDialect` 影响：

```go
orders := dbx.MustModel(new(Order))                                          // 跟随全局默认
audit  := dbx.MustModel(new(AuditLog), dbx.Dialect(dbx.DialectSQLite))      // 自带方言
mssql  := dbx.MustModel(new(OrderItem), dbx.Dialect(dbx.DialectSQLServer))  // 方括号 + @p1
```

### 多数据库注册表

`Configure / Use / Drop / List` 四个函数按名管理多个数据库。`Configure` 只存连接参数，首次 `Use` 才打开连接——程序启动时声明所有可能用到的库，只为实际用到的付连接代价。

```go
dbx.Configure("main", dbx.DBConfig{
    Driver:   "mysql",
    Host:     "10.0.0.5",
    Port:     3307,
    Username: "app",
    Password: "s3cret",
    DBName:   "orders",
    Params:   map[string]string{"charset": "utf8mb4", "parseTime": "true"},
})

db, err := dbx.Use("main")
err = UserModel.GetContext(ctx, db, &u, "", "username=?", "bob")
```

`DBConfig` 每个字段都带 JSON/TOML/YAML 标签，可直接从配置文件读入。显式 `DSN` 优先于地址字段拼装的 DSN；驱动包不认识的需手填 `DSN`。两个连接生命周期字段（`ConnMaxLifetime`、`ConnMaxIdleTime`）是整秒 `int64`，配置文件写裸整数即可，库内部转 `time.Duration`。

`Open` 字段用于必须 bespoke 打开方式的场景：签名与 `sql.Open` 逐字一致，库把已解析的 driver 与 DSN 交给你，返回的句柄仍走池字段配置。`Open` 拥有从调用到返回句柄的全部职责（含 ping 校验），无需额外钩子。

需要"自己开一个库、不进注册表"的场景用 `dbx.Open(cfg)`——句柄归调用方。

### 读写分离

```go
db := dbx.ReadWrite(writeDB, read1, read2, read3)
```

`ReadWriteDB` 把读路由到副本池（轮询），写与事务钉到主库。路由按操作而非解析 SQL：`QueryContext`/`QueryRowContext` 走读库，`ExecContext`/`BeginTx` 走写库。需要纠正路由的语句（如 `SELECT ... FOR UPDATE`、必须看到刚写的读）用 `db.WriteDB()` 显式打主库：

```go
err := dbx.QueryRowContext(ctx, db.WriteDB(), &u,
    "SELECT id FROM t_user WHERE id=? FOR UPDATE", 42)
```

只传一个写库时退化为普通单库句柄。事务在写库上开启，因此能读到自己的写并提交——这是它能安全交给 `Transact` 的原因。

### 其他能力

- **IN 子句**：`dbx.In("id in (?) and status=?", ids, "active")` 把 slice 展开为占位符，空 slice 退化为 `NULL`
- **裸 SQL**：`dbx.QueryRowContext`/`QueryContext`/`ExecContext` 无需 Model 即可运行并扫描
- **日志**：`dbx.SetLogger` 安装回调，收 SQL、参数、耗时、错误；`dbx.StdLogger(w)` 一行接入标准库 log
- **Join**：自建 SQL 后把 `*sql.Rows` 交给 `dbx.ScanRows`/`ScanRow`，目标结构体只需有查询返回的列

### 错误分类

所有 Model 方法返回的驱动错误都会附带产生它的 SQL 语句，并在可识别时附加语义 sentinel：

| sentinel | 含义 |
|----------|------|
| `ErrDuplicateKey` | 重复键：唯一键或主键冲突 |
| `ErrConstraint` | NOT NULL、CHECK 等其它约束冲突 |
| `ErrForeignKey` | 外键引用的行不存在 |
| `ErrNoTable` | 目标表不存在 |
| `ErrDeadlock` | 死锁或锁超时，可重试 |

重复键也是约束冲突：分类为 `ErrDuplicateKey` 的错误同时匹配 `ErrConstraint`。只想放过重复的就测 `ErrDuplicateKey`，想覆盖全部约束冲突的照旧测 `ErrConstraint`，无需改动。

用 `errors.Is` 按类别分支，无需匹配驱动文案：

```go
if err := UserModel.InsertContext(ctx, db, &u); err != nil {
    if errors.Is(err, dbx.ErrDuplicateKey) {
        return nil // 重复上报，忽略
    }
    return err // 其他错误，报警
}
```

驱动原始错误仍在链上，`errors.As` 可做更细的区分：

```go
var mysqlErr *mysql.MySQLError
if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
    // duplicate entry
}
```

分类不 import 任何驱动：依次尝试接口方法（`Code()`/`SQLState()`）、导出字段（`Number`/`Code`/`ExtendedCode`，不论 int 宽度）、文本兜底。不认识的码不是终点——下一层还有机会，所以 SQLite 关掉扩展码时只剩主码 19 也能分类，SQL Server 的 547 外键/主键/检查冲突同码时靠文案区分。无法匹配的错误不带 sentinel，行为与旧版一致。

`ErrNoRows` 由 `GetContext` 裸返回，`errors.Is(err, sql.ErrNoRows)` 不受影响。

## 设计约束

- 纯标准库，无 CGO，兼容 Go 1.16
- `Model` 不持有连接句柄，包级模型并发安全
- 数据库始终显式传入每个查询函数，注册表只负责把名字解析成句柄
- 写入必须精确匹配模型：模型期望而值无法供给的列会被静默丢弃或零值覆盖，故 INSERT/UPDATE 不接受与模型类型不同的目标

## 已知限制

- Postgres 的 `INSERT ... RETURNING` 与 MySQL 的 `CALL` 走 `QueryContext` 会被路由到只读副本，需用 `WriteDB()` 显式打主库
