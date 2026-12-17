package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type PostgresConfig struct {
	Host     string
	Port     string
	Database string
	User     string
	Password string
	SSLMode  string
	SSLRoot  string
}

func OpenPostgres(settings PostgresConfig) (*sql.DB, error) {
	if settings.Host == "" || settings.Port == "" || settings.Database == "" || settings.User == "" || settings.Password == "" || settings.SSLMode == "" {
		return nil, errors.New("PostgreSQL host, port, database, user, password and SSL mode are required")
	}
	port, err := strconv.Atoi(settings.Port)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid PostgreSQL port")
	}
	switch settings.SSLMode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return nil, errors.New("invalid PostgreSQL SSL mode")
	}
	connectionURL := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(settings.User, settings.Password),
		Host:   net.JoinHostPort(settings.Host, settings.Port),
		Path:   "/" + settings.Database,
	}
	query := connectionURL.Query()
	query.Set("sslmode", settings.SSLMode)
	if settings.SSLRoot != "" {
		query.Set("sslrootcert", settings.SSLRoot)
	}
	connectionURL.RawQuery = query.Encode()
	config, err := pgx.ParseConfig(connectionURL.String())
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	connector := stdlib.GetConnector(*config)
	database := sql.OpenDB(postgresConnector{connector})
	if err := database.Ping(); err != nil {
		database.Close()
		return nil, fmt.Errorf("PostgreSQL connection failed: %w", err)
	}
	return database, nil
}

type postgresConnector struct{ driver.Connector }

func (c postgresConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return postgresConn{conn}, nil
}

type postgresConn struct{ driver.Conn }

func (c postgresConn) Prepare(query string) (driver.Stmt, error) {
	converted, err := postgresParameters(query)
	if err != nil {
		return nil, err
	}
	return c.Conn.Prepare(converted)
}

func (c postgresConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	converted, err := postgresParameters(query)
	if err != nil {
		return nil, err
	}
	if conn, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return conn.PrepareContext(ctx, converted)
	}
	return c.Conn.Prepare(converted)
}

func (c postgresConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	if conn, ok := c.Conn.(driver.ConnBeginTx); ok {
		return conn.BeginTx(ctx, options)
	}
	return nil, errors.New("PostgreSQL driver does not support transactions")
}

func (c postgresConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	conn, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	converted, err := postgresParameters(query)
	if err != nil {
		return nil, err
	}
	return conn.ExecContext(ctx, converted, args)
}

func (c postgresConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	conn, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	converted, err := postgresParameters(query)
	if err != nil {
		return nil, err
	}
	return conn.QueryContext(ctx, converted, args)
}

func (c postgresConn) Ping(ctx context.Context) error {
	if conn, ok := c.Conn.(driver.Pinger); ok {
		return conn.Ping(ctx)
	}
	return nil
}

func (c postgresConn) ResetSession(ctx context.Context) error {
	if conn, ok := c.Conn.(driver.SessionResetter); ok {
		return conn.ResetSession(ctx)
	}
	return nil
}

func (c postgresConn) IsValid() bool {
	if conn, ok := c.Conn.(driver.Validator); ok {
		return conn.IsValid()
	}
	return true
}

// postgresParameters converts SQL placeholders without altering quoted text or comments.
func postgresParameters(query string) (string, error) {
	var out strings.Builder
	argument := 0
	for index := 0; index < len(query); {
		switch {
		case query[index] == '\'' || query[index] == '"':
			quote := query[index]
			start := index
			closed := false
			index++
			for index < len(query) {
				if query[index] == quote {
					index++
					if index < len(query) && query[index] == quote {
						index++
						continue
					}
					closed = true
					break
				}
				index++
			}
			if !closed {
				return "", errors.New("unterminated SQL quote")
			}
			out.WriteString(query[start:index])
		case strings.HasPrefix(query[index:], "--"):
			end := strings.IndexByte(query[index:], '\n')
			if end < 0 {
				out.WriteString(query[index:])
				return out.String(), nil
			}
			out.WriteString(query[index : index+end+1])
			index += end + 1
		case strings.HasPrefix(query[index:], "/*"):
			end := strings.Index(query[index+2:], "*/")
			if end < 0 {
				return "", errors.New("unterminated SQL comment")
			}
			end += index + 4
			out.WriteString(query[index:end])
			index = end
		case query[index] == '$':
			end := index + 1
			for end < len(query) && (query[end] == '_' || query[end] >= 'a' && query[end] <= 'z' || query[end] >= 'A' && query[end] <= 'Z' || end > index+1 && query[end] >= '0' && query[end] <= '9') {
				end++
			}
			if end < len(query) && query[end] == '$' {
				delimiter := query[index : end+1]
				closeAt := strings.Index(query[end+1:], delimiter)
				if closeAt < 0 {
					return "", errors.New("unterminated SQL dollar quote")
				}
				closeAt += end + 1 + len(delimiter)
				out.WriteString(query[index:closeAt])
				index = closeAt
			} else {
				out.WriteByte(query[index])
				index++
			}
		case query[index] == '?':
			argument++
			fmt.Fprintf(&out, "$%d", argument)
			index++
		default:
			out.WriteByte(query[index])
			index++
		}
	}
	return out.String(), nil
}
