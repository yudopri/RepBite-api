-- ============================================================================
-- Gym & Nutrition Tracker - MySQL Schema (Bagian 1, revisi MySQL)
-- Target : MySQL 8.0.16+ di Ubuntu VPS
--          (butuh CHECK yang benar-benar ditegakkan 8.0.16+, expression
--           default, dan generated column; belum terverifikasi di MariaDB)
-- Driver : github.com/go-sql-driver/mysql via database/sql (lihat .env.example)
-- Cara pasang di VPS (sebagai root MySQL, sekali saja):
--   CREATE DATABASE gymrat CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
--   CREATE USER 'gymrat'@'127.0.0.1' IDENTIFIED BY 'ganti-password-kuat';
--   GRANT ALL PRIVILEGES ON gymrat.* TO 'gymrat'@'127.0.0.1';
--   FLUSH PRIVILEGES;
-- Lalu terapkan skema ini:
--   mysql -h127.0.0.1 -ugymrat -p gymrat < schema.sql
-- ============================================================================
--
-- KONTRAK SYNC (wajib dipatuhi Bagian 2 & aplikasi mobile):
--   * Setiap tabel data (splits s/d nutrition_logs) memiliki:
--       id         CHAR(36) -> PK UUID teks dari client (SQLite HP).
--                  Aplikasi Go WAJIB menormalkan semua UUID ke lowercase
--                  sebelum insert/query karena kolom ini ascii_bin
--                  (case-sensitive) demi foreign key yang konsisten.
--       created_at / updated_at DATETIME(6) UTC (dari client saat push,
--                  karena itu server TIDAK memakai ON UPDATE CURRENT_TIMESTAMP
--                  di sini; updated_at client = kunci Last-Writer-Wins).
--                  DSN driver memakai loc=UTC&parseTime=true.
--       deleted_at DATETIME(6) NULL -> tombstone soft-delete. Baris terhapus
--                  tetap disimpan agar /api/sync/pull bisa memberi tahu HP
--                  untuk ikut menghapusnya secara lokal.
--       meta       JSON -> field tambahan dari app yg belum dimodelkan kolom,
--                  agar data mobile tidak hilang saat schema server berkembang.
--   * Push  : INSERT ... ON DUPLICATE KEY UPDATE per id, hanya jika
--             updated_at dari client >= yg di server.
--   * Pull  : SELECT ... WHERE updated_at > ?  (termasuk tombstone),
--             diurutkan updated_at ASC.
--   * MySQL tidak punya partial unique index (pengganti WHERE deleted_at
--     IS NULL seperti di PostgreSQL); di sini dipakai GENERATED COLUMN
--     "active_*" yang hanya terisi saat baris belum terhapus, lalu
--     UNIQUE KEY di atasnya. NULL pada generated column tidak ikut konflik.
--   * Semua timestamp dikirim/diterima API sebagai ISO-8601 UTC (RFC3339);
--     MySQL DATETIME(6) menyimpan nilai UTC apa adanya (server VPS & PHP/
--     driver harus sama-sama UTC, lihat loc=UTC di DSN).
-- ============================================================================

-- ============================================================================
-- 1. users + user_sessions  (Autentikasi Google)
-- ============================================================================

CREATE TABLE IF NOT EXISTS users (
    id            CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    email         VARCHAR(320) NOT NULL,              -- email Google terverifikasi, lowercase
    google_sub    VARCHAR(255) NULL,                  -- claim "sub" dari Google ID token
    display_name  VARCHAR(255) NULL,
    avatar_url    VARCHAR(2048) NULL,
    created_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    last_login_at DATETIME(6) NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uq_users_email (email),
    UNIQUE KEY uq_users_google_sub (google_sub)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='Identitas Google Sign-In. Akun dibuat saat login pertama.';

CREATE TABLE IF NOT EXISTS user_sessions (
    id           CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    user_id      CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    email        VARCHAR(320) NOT NULL,               -- email akun saat sesi dibuat
    -- KEPUTUSAN KEAMANAN: token plaintext TIDAK disimpan.
    -- Yang disimpan = SHA-256(session_token) hex 64 char. session_token asli
    -- (32-byte random, hex 64 char) hanya pernah ada di respons login + HP.
    -- Bocornya DB tidak bisa dipakai langsung untuk login.
    token_hash   CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    last_used_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    expires_at   DATETIME(6) NOT NULL,               -- created + 7 hari; di-slide tiap request valid
    revoked_at   DATETIME(6) NULL,                   -- logout / revoke manual
    user_agent   VARCHAR(512) NULL,                  -- dipotong aplikasi bila kepanjangan
    ip_address   VARCHAR(45) NULL,                   -- IPv4/IPv6 dari X-Forwarded-For (Nginx) / RemoteAddr
    PRIMARY KEY (id),
    UNIQUE KEY uq_user_sessions_token_hash (token_hash),
    KEY idx_user_sessions_expires_at (expires_at),
    KEY idx_user_sessions_user_id (user_id),
    CONSTRAINT chk_user_sessions_expires_after_created CHECK (expires_at > created_at),
    CONSTRAINT fk_user_sessions_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='Sliding session 7 hari. Middleware memperpanjang expires_at=NOW(6)+7 hari dan last_used_at=NOW(6) di setiap request valid.';

-- ============================================================================
-- 2. Gym: splits -> workout_days; exercises; workout_sessions -> set_logs
-- ============================================================================

CREATE TABLE IF NOT EXISTS splits (
    id         CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    name       VARCHAR(255) NOT NULL CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    color      VARCHAR(9) NULL,                        -- opsional: hex #RRGGBB dari app
    sort_order INT NOT NULL DEFAULT 0 CHECK (sort_order >= 0),
    is_active  TINYINT(1) NOT NULL DEFAULT 1,
    notes      TEXT NULL,
    meta       JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at DATETIME(6) NULL,
    PRIMARY KEY (id),
    KEY idx_splits_updated_at (updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS workout_days (
    id              CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    split_id        CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    day_of_week     TINYINT UNSIGNED NULL CHECK (day_of_week BETWEEN 1 AND 7), -- ISO: 1=Senin .. 7=Minggu, NULL boleh (hari bebas)
    name            VARCHAR(255) NOT NULL DEFAULT '',
    sort_order      INT NOT NULL DEFAULT 0 CHECK (sort_order >= 0),
    meta            JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at      DATETIME(6) NULL,
    active_day_of_week TINYINT UNSIGNED GENERATED ALWAYS AS (IF(deleted_at IS NULL, day_of_week, NULL)) STORED,
    PRIMARY KEY (id),
    KEY idx_workout_days_split_id (split_id),
    KEY idx_workout_days_updated_at (updated_at),
    -- Satu split tidak boleh punya 2 hari aktif di weekday yang sama.
    UNIQUE KEY uq_workout_days_split_day (split_id, active_day_of_week),
    CONSTRAINT fk_workout_days_split FOREIGN KEY (split_id) REFERENCES splits (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS exercises (
    id           CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    name         VARCHAR(255) NOT NULL CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    muscle_group VARCHAR(100) NOT NULL DEFAULT 'other', -- bebas: chest/back/legs/... (JANGAN di-CHECK ketat,
                                                        -- nama dari app bisa Indonesia: dada/punggung/dll)
    equipment    VARCHAR(255) NULL,
    instructions TEXT NULL,
    sort_order   INT NOT NULL DEFAULT 0 CHECK (sort_order >= 0),
    meta         JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at   DATETIME(6) NULL,
    PRIMARY KEY (id),
    KEY idx_exercises_updated_at (updated_at),
    KEY idx_exercises_muscle_group (muscle_group)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS workout_sessions (
    id               CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    workout_day_id   CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
    split_id         CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
    title            VARCHAR(255) NULL,
    status           VARCHAR(20) NOT NULL DEFAULT 'completed'
                     CHECK (status IN ('in_progress','completed','abandoned')),
    started_at       DATETIME(6) NOT NULL,
    finished_at      DATETIME(6) NULL,
    duration_minutes INT NULL CHECK (duration_minutes IS NULL OR duration_minutes >= 0),
    notes            TEXT NULL,
    meta             JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at       DATETIME(6) NULL,
    PRIMARY KEY (id),
    KEY idx_workout_sessions_started_at (started_at),
    KEY idx_workout_sessions_updated_at (updated_at),
    KEY idx_workout_sessions_day_id (workout_day_id),
    KEY idx_workout_sessions_split_id (split_id),
    CONSTRAINT chk_workout_sessions_finish_after_start
        CHECK (finished_at IS NULL OR finished_at >= started_at),
    CONSTRAINT fk_workout_sessions_day FOREIGN KEY (workout_day_id) REFERENCES workout_days (id) ON DELETE SET NULL,
    CONSTRAINT fk_workout_sessions_split FOREIGN KEY (split_id) REFERENCES splits (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS set_logs (
    id                 CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    workout_session_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    exercise_id        CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    set_number         INT NOT NULL CHECK (set_number >= 1),
    reps               INT NULL CHECK (reps IS NULL OR reps >= 0),
    weight_kg          DECIMAL(8,2) NULL CHECK (weight_kg IS NULL OR weight_kg >= 0),
    rpe                DECIMAL(3,1) NULL CHECK (rpe IS NULL OR (rpe >= 1 AND rpe <= 10)),
    is_warmup          TINYINT(1) NOT NULL DEFAULT 0,
    notes              TEXT NULL,
    performed_at       DATETIME(6) NULL,
    meta               JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at         DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at         DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at         DATETIME(6) NULL,
    active_set_number  INT GENERATED ALWAYS AS (IF(deleted_at IS NULL, set_number, NULL)) STORED,
    PRIMARY KEY (id),
    KEY idx_set_logs_session_id (workout_session_id),
    KEY idx_set_logs_exercise_id (exercise_id),
    KEY idx_set_logs_updated_at (updated_at),
    -- Satu sesi+latihan tidak boleh punya 2 set aktif dengan nomor sama.
    UNIQUE KEY uq_set_logs_session_exercise_set (workout_session_id, exercise_id, active_set_number),
    CONSTRAINT fk_set_logs_session FOREIGN KEY (workout_session_id) REFERENCES workout_sessions (id) ON DELETE CASCADE,
    CONSTRAINT fk_set_logs_exercise FOREIGN KEY (exercise_id) REFERENCES exercises (id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- ============================================================================
-- 3. Nutrition: food_presets + nutrition_logs (termasuk hasil Gemini AI)
-- ============================================================================

CREATE TABLE IF NOT EXISTS food_presets (
    id            CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    name          VARCHAR(255) NOT NULL CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    category      VARCHAR(100) NULL,                    -- mis. "lauk", "karbo", "minuman" (bebas)
    serving_gram  DECIMAL(8,1) NULL CHECK (serving_gram IS NULL OR serving_gram > 0),
    kalori_kkal   DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (kalori_kkal >= 0),
    protein_g     DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (protein_g >= 0),
    karbohidrat_g DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (karbohidrat_g >= 0),
    lemak_g       DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (lemak_g >= 0),
    notes         TEXT NULL,
    meta          JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at    DATETIME(6) NULL,
    PRIMARY KEY (id),
    KEY idx_food_presets_updated_at (updated_at),
    KEY idx_food_presets_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS nutrition_logs (
    id             CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT (UUID()),
    logged_at      DATETIME(6) NOT NULL,               -- waktu makan/konsumsi (dari client, UTC)
    meal_type      VARCHAR(20) NOT NULL
                   CHECK (meal_type IN ('breakfast','lunch','dinner','snack')),
    food_name      VARCHAR(255) NOT NULL CHECK (CHAR_LENGTH(TRIM(food_name)) > 0),
    estimasi_gram  DECIMAL(8,1) NULL CHECK (estimasi_gram IS NULL OR estimasi_gram >= 0),
    kalori_kkal    DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (kalori_kkal >= 0),
    protein_g      DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (protein_g >= 0),
    karbohidrat_g  DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (karbohidrat_g >= 0),
    lemak_g        DECIMAL(8,1) NOT NULL DEFAULT 0 CHECK (lemak_g >= 0),
    source         VARCHAR(20) NOT NULL DEFAULT 'manual'
                   CHECK (source IN ('manual','photo_ai','preset')),
    preset_id      CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
    -- Raw hasil Gemini terakhir (items[] + total) untuk audit & re-analisis.
    -- BUKAN foto mentahnya: foto tidak disimpan di server (privacy + hemat disk VPS).
    photo_analysis JSON NULL,
    notes          TEXT NULL,
    meta           JSON NOT NULL DEFAULT (JSON_OBJECT()),
    created_at     DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at     DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    deleted_at     DATETIME(6) NULL,
    PRIMARY KEY (id),
    KEY idx_nutrition_logs_logged_at (logged_at),
    KEY idx_nutrition_logs_updated_at (updated_at),
    KEY idx_nutrition_logs_meal_type (meal_type),
    CONSTRAINT fk_nutrition_logs_preset FOREIGN KEY (preset_id) REFERENCES food_presets (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- ============================================================================
-- OPS LANJUTAN (jalankan via cron di VPS, bukan bagian migrate awal):
--   -- Bersihkan sesi yang sudah lama kedaluwarsa:
--   DELETE FROM user_sessions WHERE expires_at < NOW(6) - INTERVAL 30 DAY;
--   -- (atau revoke semua sesi user tertentu saat ganti HP; email lowercase:)
--   UPDATE user_sessions SET revoked_at = NOW(6)
--     WHERE email = 'email-kamu@example.com' AND revoked_at IS NULL;
--
-- CONTOH SEED (opsional, hapus sebelum production bila tidak dipakai):
--   INSERT IGNORE INTO splits (id, name, sort_order) VALUES
--     ('11111111-1111-1111-1111-111111111111', 'Push / Pull / Legs', 0);
-- ============================================================================

-- Versi migrasi skema yang telah diterapkan; migrations/002_user_data_ownership.sql
-- mengisi owner data lama dan menambahkan isolasi data per user.
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    VARCHAR(100) NOT NULL,
    applied_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
