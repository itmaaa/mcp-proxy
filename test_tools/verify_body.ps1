# 单 case 验证用，直接 inline
$EndpointUrl = 'http://127.0.0.1:18993/mcp/'

function Invoke-McpToolCall {
    param([string]$EndpointUrl, [string]$ToolName, [string]$ToolArgsFile)
    $ToolArgsJson = [System.IO.File]::ReadAllText($ToolArgsFile).Trim()
    $initBody = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"clientInfo":{"name":"t","version":"1"}}}'
    $initFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($initFile, $initBody)
    $initOut = [System.IO.Path]::GetTempFileName(); $initHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $initOut -D $initHdr -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -X POST --data-binary "@$initFile" $EndpointUrl | Out-Null
    $sidLine = (Get-Content $initHdr | Where-Object { $_ -match '^(?i)Mcp-Session-Id:' } | Select-Object -First 1)
    $sessionId = ($sidLine -split ':\s*', 2)[1].Trim()
    $notifFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($notifFile, '{"jsonrpc":"2.0","method":"notifications/initialized"}')
    & curl.exe -s -o $null -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$notifFile" $EndpointUrl | Out-Null
    $callPayload = '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"' + $ToolName + '","arguments":' + $ToolArgsJson + '}}'
    $callFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($callFile, $callPayload)
    $callOut = [System.IO.Path]::GetTempFileName(); $callHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $callOut -D $callHdr -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$callFile" $EndpointUrl | Out-Null
    Write-Host "STATUS: $((Get-Content $callHdr | Where-Object { $_ -match '^HTTP/' } | Select-Object -First 1))"
    Write-Host "BODY:"
    Get-Content $callOut -Raw
    Remove-Item -Force $initOut, $initHdr, $callOut, $callHdr, $initFile, $notifFile, $callFile -ErrorAction SilentlyContinue
}

Write-Host "=== B09-wrapped: post_echo with {body:{...}} ==="
Invoke-McpToolCall -EndpointUrl $EndpointUrl -ToolName 'post_echo' -ToolArgsFile (Join-Path $PSScriptRoot 'args_b09_echo_wrapped.json')

Write-Host ""
Write-Host "=== tools/list to confirm inputSchema shape ==="
$initBody = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"clientInfo":{"name":"t","version":"1"}}}'
$initFile = [System.IO.Path]::GetTempFileName()
[System.IO.File]::WriteAllText($initFile, $initBody)
$initOut = [System.IO.Path]::GetTempFileName(); $initHdr = [System.IO.Path]::GetTempFileName()
& curl.exe -s -o $initOut -D $initHdr -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -X POST --data-binary "@$initFile" $EndpointUrl | Out-Null
$sidLine = (Get-Content $initHdr | Where-Object { $_ -match '^(?i)Mcp-Session-Id:' } | Select-Object -First 1)
$sessionId = ($sidLine -split ':\s*', 2)[1].Trim()
$notifFile = [System.IO.Path]::GetTempFileName()
[System.IO.File]::WriteAllText($notifFile, '{"jsonrpc":"2.0","method":"notifications/initialized"}')
& curl.exe -s -o $null -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$notifFile" $EndpointUrl | Out-Null
$listFile = [System.IO.Path]::GetTempFileName()
[System.IO.File]::WriteAllText($listFile, '{"jsonrpc":"2.0","id":2,"method":"tools/list"}')
$listOut = [System.IO.Path]::GetTempFileName()
& curl.exe -s -o $listOut -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$listFile" $EndpointUrl | Out-Null
Get-Content $listOut -Raw
