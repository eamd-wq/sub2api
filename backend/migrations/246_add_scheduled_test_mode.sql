-- 旧定时测试保留自动协议，新计划可明确选择 Chat Completions 或 Responses。
ALTER TABLE scheduled_test_plans
    ADD COLUMN IF NOT EXISTS mode VARCHAR(32) NOT NULL DEFAULT 'default'
    CHECK (mode IN ('default', 'responses', 'chat_completions'));
