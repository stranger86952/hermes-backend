// File: main.go
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/handler"
	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
	"github.com/stranger86952/hermes-backend/internal/service"
)

var db *sql.DB

func getEnvFirst(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func initDB() error {
	dbUser := getEnvFirst("MYSQL_USER", "DB_USER")
	dbPass := getEnvFirst("MYSQL_PWD", "DB_PASS", "MYSQL_PASSWORD")
	dbName := getEnvFirst("MYSQL_DATABASE", "DB_NAME")
	instanceConnectionName := getEnvFirst("INSTANCE_CONNECTION_NAME")
	dbHost := getEnvFirst("MYSQL_HOST", "DB_HOST")
	dbPort := getEnvFirst("MYSQL_PORT", "DB_PORT")
	if dbPort == "" {
		dbPort = "3306"
	}

	cfg := mysql.NewConfig()
	cfg.User = dbUser
	cfg.Passwd = dbPass
	cfg.DBName = dbName
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Params = map[string]string{"charset": "utf8mb4"}

	switch {
	case instanceConnectionName != "":
		cfg.Net = "unix"
		cfg.Addr = "/cloudsql/" + instanceConnectionName
	case strings.HasPrefix(dbHost, "/cloudsql/"):
		cfg.Net = "unix"
		cfg.Addr = dbHost
	case strings.HasPrefix(dbHost, "unix(") && strings.HasSuffix(dbHost, ")"):
		cfg.Net = "unix"
		cfg.Addr = strings.TrimSuffix(strings.TrimPrefix(dbHost, "unix("), ")")
	case strings.HasPrefix(dbHost, "tcp(") && strings.HasSuffix(dbHost, ")"):
		cfg.Net = "tcp"
		cfg.Addr = strings.TrimSuffix(strings.TrimPrefix(dbHost, "tcp("), ")")
	default:
		if dbHost == "" {
			dbHost = "127.0.0.1"
		}
		cfg.Net = "tcp"
		if strings.Contains(dbHost, ":") {
			cfg.Addr = dbHost
		} else {
			cfg.Addr = fmt.Sprintf("%s:%s", dbHost, dbPort)
		}
	}

	if cfg.Net == "tcp" {
		if caPath := os.Getenv("DB_SSL_CA"); caPath != "" {
			if err := registerMySQLTLS(caPath, os.Getenv("DB_SSL_CERT"), os.Getenv("DB_SSL_KEY")); err != nil {
				return fmt.Errorf("failed to register MySQL TLS config: %w", err)
			}
			cfg.TLSConfig = "custom"
		} else if _, err := os.Stat("certs/server-ca.pem"); err == nil {
			if err := registerMySQLTLS("certs/server-ca.pem", "certs/client-cert.pem", "certs/client-key.pem"); err != nil {
				return fmt.Errorf("failed to register local PEM TLS config: %w", err)
			}
			cfg.TLSConfig = "custom"
		}
	}

	var err error
	db, err = sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return fmt.Errorf("sql.Open failed: %w", err)
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("db.Ping failed: %w", err)
	}
	return nil
}

func registerMySQLTLS(caPath, certPath, keyPath string) error {
	rootCertPool := x509.NewCertPool()
	pemBytes, err := os.ReadFile(caPath)
	if err != nil {
		return err
	}
	if ok := rootCertPool.AppendCertsFromPEM(pemBytes); !ok {
		return fmt.Errorf("failed to append CA PEM")
	}

	tlsCfg := &tls.Config{
		RootCAs:            rootCertPool,
		InsecureSkipVerify: true, // Cloud SQL 自己署名サーバー証明書互換（既存動作を維持）
	}

	if certPath != "" && keyPath != "" {
		if _, err := os.Stat(certPath); err == nil {
			clientCert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err != nil {
				return err
			}
			tlsCfg.Certificates = []tls.Certificate{clientCert}
		}
	}

	return mysql.RegisterTLSConfig("custom", tlsCfg)
}

func getLocalUploadDir() string {
	uploadDir := strings.TrimSpace(os.Getenv("LOCAL_UPLOAD_DIR"))
	if uploadDir == "" {
		return "./uploads"
	}
	return uploadDir
}

func buildImageStorage(ctx context.Context) (repository.ImageStorage, error) {
	bucketName := strings.TrimSpace(os.Getenv("GCS_BUCKET_NAME"))
	if bucketName != "" {
		objectPrefix := strings.TrimSpace(os.Getenv("GCS_OBJECT_PREFIX"))
		publicBaseURL := strings.TrimSpace(os.Getenv("GCS_PUBLIC_BASE_URL"))
		return repository.NewGCSImageStorage(ctx, bucketName, objectPrefix, publicBaseURL)
	}
	uploadDir := getLocalUploadDir()
	log.Printf("INFO: GCS_BUCKET_NAME is not set; using local image storage at %s", uploadDir)
	return repository.NewLocalImageStorage(uploadDir, "/api/v1/uploads/files")
}

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found; using system environment variables")
	}

	if err := initDB(); err != nil {
		log.Fatalf("DB Init Error: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	// 共通ミドルウェア初期化
	corsMW := middleware.NewCORSFromEnv()
	authMW, err := middleware.NewAuthMiddlewareFromEnv()
	if err != nil {
		log.Fatalf("Auth Middleware Setup Error: %v", err)
	}

	// 画像ストレージ・Gemini クライアント初期化
	imageStorage, err := buildImageStorage(ctx)
	if err != nil {
		log.Fatalf("Image Storage Setup Error: %v", err)
	}
	geminiClient := ai.NewGeminiClientFromEnv(getLocalUploadDir())

	// 依存性注入（Repository -> Service -> Handler）
	categoryRepo := repository.NewCategoryRepository(db)
	userRepo := repository.NewUserRepository(db)
	itemRepo := repository.NewItemRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	notificationRepo := repository.NewNotificationRepository(db)
	engagementRepo := repository.NewEngagementRepository(db)
	negotiationRepo := repository.NewNegotiationRepository(db)
	aiRepo := repository.NewAIRepository(db)

	notificationService := service.NewNotificationService(notificationRepo)
	categoryService := service.NewCategoryService(categoryRepo)
	authService := service.NewAuthService(userRepo)
	userService := service.NewUserService(userRepo)
	uploadService := service.NewUploadService(imageStorage)
	itemService := service.NewItemService(itemRepo, engagementRepo)
	orderService := service.NewOrderService(orderRepo, notificationService)
	engagementService := service.NewEngagementService(engagementRepo, notificationService)
	negotiationService := service.NewNegotiationService(negotiationRepo, notificationService)
	aiService := service.NewAIService(aiRepo, geminiClient, itemService, engagementService)

	categoryHandler := handler.NewCategoryHandler(categoryService)
	authHandler := handler.NewAuthHandler(authService, authMW)
	userHandler := handler.NewUserHandler(userService)
	localStorage, _ := imageStorage.(*repository.LocalImageStorage)
	uploadHandler := handler.NewUploadHandler(uploadService, localStorage)
	itemHandler := handler.NewItemHandler(itemService)
	orderHandler := handler.NewOrderHandler(orderService)
	socialHandler := handler.NewSocialHandler(engagementService, notificationService)
	negotiationHandler := handler.NewNegotiationHandler(negotiationService)
	aiHandler := handler.NewAIHandler(aiService)

	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(corsMW)

	// 統一エラー形式での 404 / 405
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteError(w, http.StatusNotFound, model.ErrCodeNotFound, "指定されたエンドポイントは存在しません。", nil)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteError(w, http.StatusMethodNotAllowed, model.ErrCodeMethodNotAllowed, "許可されていないHTTPメソッドです。", nil)
	})

	// ヘルスチェック
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	// /api/v1 ルーティング（Phase 0〜4）
	r.Route("/api/v1", func(r chi.Router) {
		// Phase 0〜1: 認証不要
		r.Get("/categories", categoryHandler.List)
		r.Post("/auth/signup", authHandler.Signup)
		r.Post("/auth/login", authHandler.Login)
		r.Get("/users/{userId}", userHandler.GetPublicUser)
		r.Get("/uploads/files/{filename}", uploadHandler.ServeLocalFile)

		// Phase 2: 商品閲覧（任意認証: ログイン中なら下書き・原価・いいね・ウィッシュリスト状態補完）
		r.Group(func(r chi.Router) {
			r.Use(authMW.OptionalAuth)
			r.Get("/items", itemHandler.List)
			r.Get("/items/{itemId}", itemHandler.GetDetail)
		})

		// Phase 3: 公開コメント一覧（認証不要）
		r.Get("/items/{itemId}/comments", socialHandler.ListComments)

		// 認証必須ルート
		r.Group(func(r chi.Router) {
			r.Use(authMW.RequireAuth)

			// Phase 1
			r.Post("/auth/logout", authHandler.Logout)
			r.Get("/me", userHandler.GetMe)
			r.Patch("/me/profile", userHandler.UpdateMyProfile)
			r.Post("/uploads/images", uploadHandler.UploadImage)

			// Phase 2: 商品管理
			r.Post("/items", itemHandler.Create)
			r.Patch("/items/{itemId}", itemHandler.Update)
			r.Delete("/items/{itemId}", itemHandler.Delete)

			// Phase 2: 取引・評価
			r.Post("/orders", orderHandler.Create)
			r.Get("/orders", orderHandler.List)
			r.Get("/orders/{orderId}", orderHandler.GetDetail)
			r.Patch("/orders/{orderId}/status", orderHandler.UpdateStatus)
			r.Post("/orders/{orderId}/reviews", orderHandler.CreateReview)

			// Phase 3: 公開コメント投稿・いいね
			r.Post("/items/{itemId}/comments", socialHandler.CreateComment)
			r.Post("/items/{itemId}/like", socialHandler.LikeItem)
			r.Delete("/items/{itemId}/like", socialHandler.UnlikeItem)

			// Phase 3: 二者間交渉・価格オファー
			r.Get("/negotiations", negotiationHandler.ListThreads)
			r.Post("/items/{itemId}/negotiations", negotiationHandler.StartOrGetThread)
			r.Get("/negotiations/{threadId}/messages", negotiationHandler.ListMessages)
			r.Post("/negotiations/{threadId}/messages", negotiationHandler.CreateMessage)
			r.Post("/negotiations/{threadId}/offers/{messageId}/respond", negotiationHandler.RespondOffer)

			// Phase 3: ウィッシュリスト
			r.Get("/wishlists", socialHandler.ListWishlists)
			r.Post("/wishlists", socialHandler.UpsertWishlist)
			r.Delete("/wishlists/{itemId}", socialHandler.DeleteWishlist)

			// Phase 3: 通知
			r.Get("/notifications", socialHandler.ListNotifications)
			r.Patch("/notifications/{notificationId}/read", socialHandler.MarkNotificationRead)

			// Phase 4: AI単一窓口・出品時サイズ推定・AI設定
			r.Get("/ai/settings", aiHandler.GetSettings)
			r.Patch("/ai/settings", aiHandler.UpdateSettings)
			r.Get("/ai/sessions", aiHandler.ListSessions)
			r.Get("/ai/sessions/{sessionId}/messages", aiHandler.ListSessionMessages)
			r.Post("/ai/estimate-size", aiHandler.EstimateSize)
			r.Post("/ai/chat", aiHandler.Chat)
		})
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("Hermes backend server listening on :%s", port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("Server stopped: %v", err)
	}
}