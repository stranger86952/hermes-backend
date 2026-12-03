// File: main.go
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"

	"github.com/stranger86952/hermes-backend/internal/handler"
	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/repository"
	"github.com/stranger86952/hermes-backend/internal/service"
)

func main() {
	_ = godotenv.Overload()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	ctx := context.Background()

	// DB 接続プール初期化（既存設定を維持しつつ UTC / ParseTime を有効化）
	db, err := connectDB()
	if err != nil {
		log.Fatalf("DB Connection Error: %v", err)
	}
	defer db.Close()

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	pingCtx, cancelPing := context.WithTimeout(ctx, 10*time.Second)
	defer cancelPing()
	if err := db.PingContext(pingCtx); err != nil {
		log.Fatalf("DB Ping Error: %v", err)
	}

	// 認証ミドルウェア初期化
	authMW, err := middleware.NewAuthMiddlewareFromEnv()
	if err != nil {
		log.Fatalf("Auth Middleware Setup Error: %v", err)
	}

	// 画像ストレージ初期化（GCS_BUCKET_NAME 有無で切替）
	var (
		imageStorage repository.ImageStorage
		localStorage *repository.LocalImageStorage
		gcsStorage   *repository.GCSImageStorage
	)
	if bucket := strings.TrimSpace(os.Getenv("GCS_BUCKET_NAME")); bucket != "" {
		gcsStorage, err = repository.NewGCSImageStorage(
			ctx,
			bucket,
			os.Getenv("GCS_OBJECT_PREFIX"),
			os.Getenv("GCS_PUBLIC_BASE_URL"),
		)
		if err != nil {
			log.Fatalf("GCS Storage Setup Error: %v", err)
		}
		defer func() {
			if closeErr := gcsStorage.Close(); closeErr != nil {
				log.Printf("GCS Client Close Error: %v", closeErr)
			}
		}()
		imageStorage = gcsStorage
		log.Printf("ImageStorage: GCS (bucket=%s)", bucket)
	} else {
		uploadDir := strings.TrimSpace(os.Getenv("LOCAL_UPLOAD_DIR"))
		if uploadDir == "" {
			uploadDir = "./uploads"
		}
		localStorage, err = repository.NewLocalImageStorage(uploadDir, "/api/v1/uploads/files")
		if err != nil {
			log.Fatalf("Local Storage Setup Error: %v", err)
		}
		imageStorage = localStorage
		log.Printf("ImageStorage: Local (%s)", uploadDir)
	}

	// DI: Repository -> Service -> Handler
	categoryRepo := repository.NewCategoryRepository(db)
	userRepo := repository.NewUserRepository(db)

	categoryService := service.NewCategoryService(categoryRepo)
	authService := service.NewAuthService(userRepo)
	userService := service.NewUserService(userRepo)
	uploadService := service.NewUploadService(imageStorage)

	categoryHandler := handler.NewCategoryHandler(categoryService)
	authHandler := handler.NewAuthHandler(authService, authMW)
	userHandler := handler.NewUserHandler(userService)
	uploadHandler := handler.NewUploadHandler(uploadService, localStorage)

	// ルーター構成
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(middleware.NewCORSFromEnv())
	r.NotFound(middleware.NotFoundHandler)
	r.MethodNotAllowed(middleware.MethodNotAllowedHandler)

	// 既存ヘルスチェック維持
	r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("Hello from Go Backend!"))
	})

	// Phase 0〜1 API (/api/v1)
	r.Route("/api/v1", func(r chi.Router) {
		// 認証不要エンドポイント
		r.Get("/categories", categoryHandler.List)
		r.Post("/auth/signup", authHandler.Signup)
		r.Post("/auth/login", authHandler.Login)
		r.Get("/users/{userId}", userHandler.GetPublicUser)
		r.Get("/uploads/files/{filename}", uploadHandler.ServeLocalFile)

		// 認証必須エンドポイント
		r.Group(func(r chi.Router) {
			r.Use(authMW.RequireAuth)
			r.Post("/auth/logout", authHandler.Logout)
			r.Get("/me", userHandler.GetMe)
			r.Patch("/me/profile", userHandler.UpdateMyProfile)
			r.Post("/uploads/images", uploadHandler.UploadImage)
		})
	})

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Graceful Shutdown
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("Server shutdown error: %v", err)
		}
	}()

	log.Printf("Server running on port %s...", port)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Server failed to start: %v", err)
	}
}

// DB接続処理（既存 Cloud SQL / ローカル接続設定を維持し、UTC + ParseTime を追加）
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
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Params = map[string]string{
		"time_zone": "'+00:00'",
		"charset":   "utf8mb4",
	}

	if strings.HasPrefix(host, "unix(") && strings.HasSuffix(host, ")") {
		cfg.Net = "unix"
		cfg.Addr = strings.TrimSuffix(strings.TrimPrefix(host, "unix("), ")")
	} else {
		cfg.Net = "tcp"
		if host != "" && !strings.Contains(host, ":") {
			host = host + ":3306"
		}
		cfg.Addr = host

		// デフォルトは既存通り certs/*.pem を使った Cloud SQL TLS 接続。
		// ローカル Docker MySQL 等で証明書を使わない場合のみ MYSQL_DISABLE_TLS=true で無効化可能。
		if !strings.EqualFold(strings.TrimSpace(os.Getenv("MYSQL_DISABLE_TLS")), "true") {
			if err := registerCloudSQLTLS(); err != nil {
				return nil, fmt.Errorf("TLS setup failed: %w", err)
			}
			cfg.TLSConfig = "custom"
		}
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