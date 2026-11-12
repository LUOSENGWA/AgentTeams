module github.com/agentscope-ai/AgentTeams/agentteams-service

<<<<<<< HEAD
go 1.26.11

require (
	github.com/DATA-DOG/go-sqlmock v1.5.2
	github.com/go-sql-driver/mysql v1.8.1
)

require filippo.io/edwards25519 v1.1.1 // indirect
=======
go 1.26.10

require (
	github.com/DATA-DOG/go-sqlmock v1.5.2
	github.com/go-sql-driver/mysql v1.10.1
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/mfridman/interpolate v0.2.0 // indirect
	github.com/pressly/goose/v3 v3.30.1 // indirect
	github.com/sethvargo/go-retry v0.5.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
