# mcp-proxy Grafana Dashboard

可直接导入的 Grafana dashboard，覆盖 mcp-proxy 自带的业务指标和 Go 进程健康指标。

## 文件

- `mcp-proxy-dashboard.json` — Dashboard JSON model（schemaVersion 38，兼容 Grafana 9.5+）

## 前置条件

mcp-proxy 已在跑（默认 dashboard 端口 18081），并暴露了 `/metrics`：

```bash
curl http://localhost:18081/metrics | head -20
# 应看到 mcp_proxy_upstream_*、go_*、process_* 三类指标
```

## Prometheus 抓取配置

把下面这段加到 `prometheus.yml`：

```yaml
scrape_configs:
  - job_name: mcp-proxy
    scrape_interval: 15s
    static_configs:
      - targets: ['localhost:18081']
        labels:
          service: mcp-proxy
```

如果 mcp-proxy 跑在别的机器：

```yaml
    static_configs:
      - targets: ['10.0.0.42:18081', '10.0.0.43:18081']
        labels:
          service: mcp-proxy
```

reload Prometheus 配置：

```bash
curl -X POST http://localhost:9090/-/reload
```

到 `http://localhost:9090/targets` 确认 `mcp-proxy` job 是 UP。

## 导入 Dashboard

**方法 A：UI 导入**

1. Grafana → 左侧菜单 → Dashboards → New → Import
2. 上传 `mcp-proxy-dashboard.json`
3. `DS_PROMETHEUS` 选你的 Prometheus 数据源 → Import

**方法 B：HTTP API**

```bash
curl -X POST http://localhost:3000/api/dashboards/db \
  -H "Authorization: Bearer <API_TOKEN>" \
  -H "Content-Type: application/json" \
  -d @<(jq '{dashboard: ., overwrite: true, folderUid: ""}' docs/grafana/mcp-proxy-dashboard.json)
```

## Dashboard 结构

| 区域 | Panel | 用途 |
|---|---|---|
| **顶部 stat 行** | Total QPS | 当前总转发速率 |
| | Success Rate (5m) | 2xx 占比，红/橙/黄/绿四档阈值 |
| | P95 Upstream Latency | 全局 P95，黄/橙/红三档 |
| | Process RSS | mcp-proxy 进程驻留内存 |
| | Goroutines | 活跃 goroutine 数（看泄漏趋势） |
| | Uptime | 进程已运行时间 |
| **业务指标** | Upstream QPS by Endpoint | 按 endpoint 堆叠的转发速率 |
| | Errors by Status Class | 4xx/5xx/error/3xx 堆叠柱状（error = 传输层失败） |
| | Upstream Latency Percentiles | P50/P95/P99 折线 |
| | Top 10 Slow Routes (P95) | 表格：慢的 (endpoint, method, path) |
| **进程健康** | Goroutines | 趋势线，看是否泄漏 |
| | CPU Usage | `rate(process_cpu_seconds_total[1m])`，1.0 = 一个核 |
| | Memory: RSS / Heap In-use / Stack | 三条对比，RSS-Heap 差额可看 cgo/mmap |
| | GC Pause Time | `rate(go_gc_duration_seconds_sum[1m])` |

## 变量（Templating）

- `Datasource` — Prometheus 数据源切换
- `Endpoint` — 多选 endpoint，所有 panel 联动
- `Method` — 多选 HTTP method，所有 panel 联动

`All` 选项使用 `.+` 正则匹配，覆盖多 label 组合。

## 关键 PromQL 速查

把这几条记下来，调试时手敲比翻 dashboard 快：

```promql
# 1) 整体成功率（5m 窗口）
sum(rate(mcp_proxy_upstream_requests_total{status_class="2xx"}[5m]))
/
sum(rate(mcp_proxy_upstream_requests_total[5m]))

# 2) 各 endpoint 错误率
sum by (endpoint) (rate(mcp_proxy_upstream_requests_total{status_class=~"5xx|error"}[5m]))
/
sum by (endpoint) (rate(mcp_proxy_upstream_requests_total[5m]))

# 3) 全局 P95 延迟
histogram_quantile(0.95,
  sum by (le) (rate(mcp_proxy_upstream_request_duration_seconds_bucket[5m]))
)

# 4) 哪条 route 在 P99 最慢
topk(5, histogram_quantile(0.99,
  sum by (le, endpoint, method, path)
    (rate(mcp_proxy_upstream_request_duration_seconds_bucket[5m]))
))

# 5) 上游不可达（拒连/dial 超时/TLS 失败）
sum by (endpoint) (rate(mcp_proxy_upstream_requests_total{status_class="error"}[5m]))

# 6) Goroutine 泄漏怀疑（5m 内净增长 > 50）
go_goroutines - (go_goroutines offset 5m) > 50

# 7) GC 占 CPU 的比例（>0.05 即 5% 偏高）
rate(go_gc_duration_seconds_sum[1m])
```

## 告警规则建议

放到 Prometheus 的 `rules.yml` 里：

```yaml
groups:
  - name: mcp-proxy
    interval: 30s
    rules:
      - alert: McpProxyHighErrorRate
        expr: |
          sum by (endpoint) (rate(mcp_proxy_upstream_requests_total{status_class=~"5xx|error"}[5m]))
          / clamp_min(sum by (endpoint) (rate(mcp_proxy_upstream_requests_total[5m])), 1e-9)
          > 0.05
        for: 2m
        labels: { severity: warning }
        annotations:
          summary: "mcp-proxy {{ $labels.endpoint }} error rate {{ $value | humanizePercentage }}"

      - alert: McpProxyHighP95Latency
        expr: |
          histogram_quantile(0.95,
            sum by (le, endpoint) (rate(mcp_proxy_upstream_request_duration_seconds_bucket[5m]))
          ) > 3
        for: 5m
        labels: { severity: warning }
        annotations:
          summary: "mcp-proxy {{ $labels.endpoint }} P95 latency {{ $value }}s"

      - alert: McpProxyGoroutineLeak
        expr: deriv(go_goroutines[15m]) > 1
        for: 30m
        labels: { severity: warning }
        annotations:
          summary: "mcp-proxy goroutines growing {{ $value }}/s for 30m, possible leak"

      - alert: McpProxyDown
        expr: up{job="mcp-proxy"} == 0
        for: 1m
        labels: { severity: critical }
        annotations:
          summary: "mcp-proxy is down"
```

## 机器级指标

mcp-proxy `/metrics` 只暴露**进程级**指标。要监控所在主机的 CPU 总占用、磁盘空间、磁盘 IO、网卡流量，部署 `node_exporter` 抓 `localhost:9100/metrics`，dashboard 上拼接即可。Grafana 官方 Dashboard ID `1860` 是 node_exporter Full，配合本 dashboard 使用。
