-- Refuse to begin changing the schema if legacy data exists without an account
-- to own it. On a single-user installation, the most recently active account
-- is the account that was previously allowed by ALLOWED_EMAIL.
DROP PROCEDURE IF EXISTS gymrat_assert_legacy_data_owner;
DELIMITER //
CREATE PROCEDURE gymrat_assert_legacy_data_owner()
BEGIN
    DECLARE legacy_owner CHAR(36);
    DECLARE legacy_rows BIGINT DEFAULT 0;

    SELECT id INTO legacy_owner
    FROM users
    ORDER BY (last_login_at IS NULL), last_login_at DESC, created_at DESC
    LIMIT 1;

    SELECT
        (SELECT COUNT(*) FROM splits) +
        (SELECT COUNT(*) FROM workout_days) +
        (SELECT COUNT(*) FROM exercises) +
        (SELECT COUNT(*) FROM workout_sessions) +
        (SELECT COUNT(*) FROM set_logs) +
        (SELECT COUNT(*) FROM food_presets) +
        (SELECT COUNT(*) FROM nutrition_logs)
    INTO legacy_rows;

    IF legacy_rows > 0 AND legacy_owner IS NULL THEN
        SIGNAL SQLSTATE '45000'
            SET MESSAGE_TEXT = 'Cannot migrate user ownership: existing data has no Google user to own it';
    END IF;
END//
DELIMITER ;
CALL gymrat_assert_legacy_data_owner();
DROP PROCEDURE gymrat_assert_legacy_data_owner;

SET @legacy_owner_id = (
    SELECT id
    FROM users
    ORDER BY (last_login_at IS NULL), last_login_at DESC, created_at DESC
    LIMIT 1
);

ALTER TABLE splits
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE workout_days
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE exercises
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE workout_sessions
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE set_logs
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE food_presets
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;
ALTER TABLE nutrition_logs
    ADD COLUMN user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL AFTER id;

UPDATE splits SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE workout_days SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE exercises SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE workout_sessions SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE set_logs SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE food_presets SET user_id = @legacy_owner_id WHERE user_id IS NULL;
UPDATE nutrition_logs SET user_id = @legacy_owner_id WHERE user_id IS NULL;

ALTER TABLE splits
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_splits_user_id (user_id),
    ADD UNIQUE KEY uq_splits_id_user (id, user_id),
    ADD CONSTRAINT fk_splits_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE workout_days
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_workout_days_user_id (user_id),
    ADD UNIQUE KEY uq_workout_days_id_user (id, user_id),
    ADD CONSTRAINT fk_workout_days_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE exercises
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_exercises_user_id (user_id),
    ADD UNIQUE KEY uq_exercises_id_user (id, user_id),
    ADD CONSTRAINT fk_exercises_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE workout_sessions
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_workout_sessions_user_id (user_id),
    ADD UNIQUE KEY uq_workout_sessions_id_user (id, user_id),
    ADD CONSTRAINT fk_workout_sessions_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE set_logs
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_set_logs_user_id (user_id),
    ADD UNIQUE KEY uq_set_logs_id_user (id, user_id),
    ADD CONSTRAINT fk_set_logs_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE food_presets
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_food_presets_user_id (user_id),
    ADD UNIQUE KEY uq_food_presets_id_user (id, user_id),
    ADD CONSTRAINT fk_food_presets_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE nutrition_logs
    MODIFY user_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ADD KEY idx_nutrition_logs_user_id (user_id),
    ADD UNIQUE KEY uq_nutrition_logs_id_user (id, user_id),
    ADD CONSTRAINT fk_nutrition_logs_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;

ALTER TABLE workout_days
    DROP FOREIGN KEY fk_workout_days_split,
    ADD CONSTRAINT fk_workout_days_split_user
        FOREIGN KEY (split_id, user_id) REFERENCES splits (id, user_id) ON DELETE CASCADE;
ALTER TABLE workout_sessions
    DROP FOREIGN KEY fk_workout_sessions_day,
    DROP FOREIGN KEY fk_workout_sessions_split,
    ADD CONSTRAINT fk_workout_sessions_day_user
        FOREIGN KEY (workout_day_id, user_id) REFERENCES workout_days (id, user_id) ON DELETE RESTRICT,
    ADD CONSTRAINT fk_workout_sessions_split_user
        FOREIGN KEY (split_id, user_id) REFERENCES splits (id, user_id) ON DELETE RESTRICT;
ALTER TABLE set_logs
    DROP FOREIGN KEY fk_set_logs_session,
    DROP FOREIGN KEY fk_set_logs_exercise,
    ADD CONSTRAINT fk_set_logs_session_user
        FOREIGN KEY (workout_session_id, user_id) REFERENCES workout_sessions (id, user_id) ON DELETE CASCADE,
    ADD CONSTRAINT fk_set_logs_exercise_user
        FOREIGN KEY (exercise_id, user_id) REFERENCES exercises (id, user_id) ON DELETE RESTRICT;
ALTER TABLE nutrition_logs
    DROP FOREIGN KEY fk_nutrition_logs_preset,
    ADD CONSTRAINT fk_nutrition_logs_preset_user
        FOREIGN KEY (preset_id, user_id) REFERENCES food_presets (id, user_id) ON DELETE RESTRICT;

INSERT INTO schema_migrations (version) VALUES ('002_user_data_ownership');
