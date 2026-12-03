package main

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"
)

type User struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

func main() {
	// .env ファイルの読み込み（ローカル実行用）
	_ = godotenv.Overload()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// CORS ヘッダー設定関数
	enableCORS := func(w http.ResponseWriter) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	}

	// ① Health Check 用
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		enableCORS(w)
		w.Write([]byte("Hello from Go Backend!"))
	})

	// ② Cloud SQL の users テーブル取得用
	http.HandleFunc("/users", func(w http.ResponseWriter, r *http.Request) {
		enableCORS(w)
		if r.Method == "OPTIONS" {
			return
		}

		db, err := connectDB()
		if err != nil {
			http.Error(w, fmt.Sprintf("DB Connection Error: %v", err), http.StatusInternalServerError)
			return
		}
		defer db.Close()

		rows, err := db.Query("SELECT id, name, email FROM users")
		if err != nil {
			http.Error(w, fmt.Sprintf("Query Error: %v", err), http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		var users []User
		for rows.Next() {
			var u User
			if err := rows.Scan(&u.ID, &u.Name, &u.Email); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			users = append(users, u)
		}

		if users == nil {
			users = []User{}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(users)
	})

	log.Printf("Server running on port %s...", port)
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
}

// DB接続処理
func connectDB() (*sql.DB, error) {
	user := os.Getenv("MYSQL_USER")
	pwd := os.Getenv("MYSQL_PWD")
	host := os.Getenv("MYSQL_HOST")
	dbname := os.Getenv("MYSQL_DATABASE")

	cfg := mysql.NewConfig()
	cfg.User = user
	cfg.Passwd = pwd
	cfg.DBName = dbname
	cfg.AllowNativePasswords = true

	if strings.HasPrefix(host, "unix(") && strings.HasSuffix(host, ")") {
		// Cloud Run 等での UNIX ソケット接続用（ソケット自体が暗号化経路のためTLS不要）
		cfg.Net = "unix"
		cfg.Addr = strings.TrimSuffix(strings.TrimPrefix(host, "unix("), ")")
	} else {
		// ローカルからの TCP 接続用（SSL証明書を読み込んで暗号化通信を有効化）
		if err := registerCloudSQLTLS(); err != nil {
			return nil, fmt.Errorf("TLS setup failed: %w", err)
		}
		cfg.Net = "tcp"
		if host != "" && !strings.Contains(host, ":") {
			host = host + ":3306"
		}
		cfg.Addr = host
		cfg.TLSConfig = "custom"
	}

	return sql.Open("mysql", cfg.FormatDSN())
}

// 同じディレクトリの PEM ファイルを読み込んで TLS 設定を登録
func registerCloudSQLTLS() error {
	rootCertPool := x509.NewCertPool()
	pem, err := os.ReadFile("certs/server-ca.pem")
	if err != nil {
		return fmt.Errorf("certs/server-ca.pem の読み込み失敗: %w", err)
	}
	if ok := rootCertPool.AppendCertsFromPEM(pem); !ok {
		return fmt.Errorf("certs/server-ca.pem のパース失敗")
	}

	clientCert := make([]tls.Certificate, 0, 1)
	certs, err := tls.LoadX509KeyPair("certs/client-cert.pem", "certs/client-key.pem")
	if err != nil {
		return fmt.Errorf("クライアント証明書の読み込み失敗: %w", err)
	}
	clientCert = append(clientCert, certs)

	return mysql.RegisterTLSConfig("custom", &tls.Config{
		RootCAs:            rootCertPool,
		Certificates:       clientCert,
		InsecureSkipVerify: true, // Cloud SQL はIP直接続のためホスト名検証をスキップ（CA検証は有効）
	})
}
