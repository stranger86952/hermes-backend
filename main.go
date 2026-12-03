package main

import (
	"bytes"
	"context"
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
	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"google.golang.org/genai"
)

type User struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Markdown -> 安全なHTML に変換するヘルパー関数
var (
	mdParser = goldmark.New(
		goldmark.WithExtensions(extension.GFM), // テーブルや取り消し線などのGitHub拡張に対応
	)
	htmlPolicy = bluemonday.UGCPolicy() // XSS対策（安全なHTMLタグのみ許可）
)

func renderSafeHTML(markdownText string) string {
	var buf bytes.Buffer
	if err := mdParser.Convert([]byte(markdownText), &buf); err != nil {
		return htmlPolicy.Sanitize(markdownText)
	}
	return htmlPolicy.Sanitize(buf.String())
}

func enableCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}

func main() {
	_ = godotenv.Overload()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// ① Health Check 用
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		enableCORS(w)
		w.Write([]byte("Hello from Go Backend!"))
	})

	// ② Cloud SQL の users テーブル直接取得用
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

	// ③ Gemini API + Function Calling テスト用
	http.HandleFunc("/ai/users", handleAIUsers)

	log.Printf("Server running on port %s...", port)
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
}

// Gemini Function Calling ハンドラー
func handleAIUsers(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method == "OPTIONS" {
		return
	}

	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		http.Error(w, "GEMINI_API_KEY is not set", http.StatusInternalServerError)
		return
	}

	ctx := context.Background()
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  apiKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		http.Error(w, fmt.Sprintf("Gemini Client Error: %v", err), http.StatusInternalServerError)
		return
	}

	config := &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(
			"あなたはユーザー管理アシスタントです。アクセスできるデータベース情報は users テーブル（ID, Name, Email）のみです。他のテーブルへの権限はありません。",
			genai.RoleUser,
		),
		Tools: []*genai.Tool{
			{
				FunctionDeclarations: []*genai.FunctionDeclaration{
					{
						Name:        "getUsers",
						Description: "登録されているユーザーの一覧（ID, Name, Email）を取得します。他の情報は取得できません。",
						Parameters: &genai.Schema{
							Type: genai.TypeObject,
						},
					},
				},
			},
		},
	}

	prompt := r.URL.Query().Get("q")
	if prompt == "" {
		prompt = "登録されているユーザーの一覧と、それぞれのメールアドレスを分かりやすく教えてください。"
	}

	modelName := "gemini-3.5-flash-lite"
	contents := []*genai.Content{
		genai.NewContentFromText(prompt, genai.RoleUser),
	}

	// ① Gemini へ初期送信
	resp, err := client.Models.GenerateContent(ctx, modelName, contents, config)
	if err != nil {
		http.Error(w, fmt.Sprintf("Gemini GenerateContent Error: %v", err), http.StatusInternalServerError)
		return
	}

	// ② FunctionCall の判定
	if len(resp.Candidates) > 0 && resp.Candidates[0].Content != nil {
		for _, part := range resp.Candidates[0].Content.Parts {
			if part.FunctionCall != nil && part.FunctionCall.Name == "getUsers" {
				db, err := connectDB()
				if err != nil {
					http.Error(w, fmt.Sprintf("DB Error: %v", err), http.StatusInternalServerError)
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
						break
					}
					users = append(users, u)
				}
				if users == nil {
					users = []User{}
				}

				contents = append(contents, resp.Candidates[0].Content)
				contents = append(contents, genai.NewContentFromFunctionResponse(
					"getUsers",
					map[string]any{"users": users},
					genai.RoleUser,
				))

				finalResp, err := client.Models.GenerateContent(ctx, modelName, contents, config)
				if err != nil {
					http.Error(w, fmt.Sprintf("Gemini FunctionResponse Error: %v", err), http.StatusInternalServerError)
					return
				}

				rawMD := finalResp.Text()
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{
					"ai_response": rawMD,
					"ai_html":     renderSafeHTML(rawMD),
				})
				return
			}
		}
	}

	// ツール呼び出しがなかった場合
	rawMD := resp.Text()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"ai_response": rawMD,
		"ai_html":     renderSafeHTML(rawMD),
	})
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
		cfg.Net = "unix"
		cfg.Addr = strings.TrimSuffix(strings.TrimPrefix(host, "unix("), ")")
	} else {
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

// PEM ファイルを読み込んで TLS 設定を登録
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
		InsecureSkipVerify: true,
	})
}
