-- Create database
CREATE DATABASE IF NOT EXISTS mcp_proxy
  DEFAULT CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;

USE mcp_proxy;

-- Table: endpoints
CREATE TABLE IF NOT EXISTS endpoints (
  name        VARCHAR(128)  NOT NULL,
  version     VARCHAR(64)   NOT NULL DEFAULT '',
  mode        VARCHAR(16)   NOT NULL DEFAULT 'http', -- http/sse/stdio
  port        INT           NOT NULL DEFAULT 0,
  host        VARCHAR(128)  NOT NULL DEFAULT '',
  timeout     VARCHAR(32)   NOT NULL DEFAULT '',
  base_url    VARCHAR(512)  NOT NULL DEFAULT '',
  doc_path    VARCHAR(512)  NOT NULL DEFAULT '',
  auth_type   VARCHAR(32)   NOT NULL DEFAULT '',
  auth_config JSON          NULL,
  headers     JSON          NULL,
  created_at  DATETIME(3)   NULL,
  updated_at  DATETIME(3)   NULL,
  gateway_url VARCHAR(512)  NOT NULL DEFAULT '',
  enabled     TINYINT(1)    NOT NULL,
  PRIMARY KEY (name) USING BTREE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC;

-- Table: app_clients
CREATE TABLE IF NOT EXISTS app_clients (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  app_id      VARCHAR(64)     NOT NULL,
  app_secret  VARCHAR(128)    NOT NULL,
  name        VARCHAR(256)    NOT NULL,
  description VARCHAR(512)    NULL,
  enabled     TINYINT(1)      NOT NULL DEFAULT 1,
  created_at  DATETIME(3)     NULL,
  updated_at  DATETIME(3)     NULL,
  PRIMARY KEY (id) USING BTREE,
  UNIQUE KEY idx_app_clients_app_id (app_id) USING BTREE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC;

-- Table: swagger_paths
CREATE TABLE IF NOT EXISTS swagger_paths (
  id           BIGINT        NOT NULL AUTO_INCREMENT,
  service_name VARCHAR(128)  NOT NULL,
  path         VARCHAR(512)  NOT NULL,
  enabled      TINYINT(1)    NOT NULL DEFAULT 0,
  created_at   DATETIME(3)   NULL,
  updated_at   DATETIME(3)   NULL,
  PRIMARY KEY (id) USING BTREE,
  UNIQUE KEY idx_service_path (service_name, path) USING BTREE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC;

-- test-params: 本地功能测试 endpoint，spec 来自 test_tools/mock_upstream（端口 18900）。
-- 跑前请先启动 mock：
--   go run ./test_tools/mock_upstream
-- 不需要时可以禁用：
--   UPDATE endpoints SET enabled=0 WHERE name='test-params';
-- 详细测试矩阵见 test_tools/TESTING.md。
INSERT INTO endpoints
  (name, enabled, version, mode, port, host, timeout, base_url, gateway_url, doc_path, auth_type, auth_config, headers)
VALUES
  ('test-params', 1, '1.0.0', 'http', 18993, '0.0.0.0', '30s',
   'http://127.0.0.1:18900', 'http://127.0.0.1:18900', '/openapi.json',
   '', NULL, NULL);

-- Table: swagger_docs
CREATE TABLE IF NOT EXISTS swagger_docs (
  id          BIGINT        NOT NULL AUTO_INCREMENT,
  name        VARCHAR(128)  NOT NULL,
  content     LONGTEXT      NULL,
  created_at  DATETIME(3)   NULL,
  updated_at  DATETIME(3)   NULL,
  PRIMARY KEY (id) USING BTREE,
  UNIQUE KEY idx_swagger_docs_name (name) USING BTREE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC;
