# Helper: 通过 streamable-HTTP MCP transport 调用一个 tools/call
# 使用方式 1（CLI）: powershell -File mcp_call.ps1 <endpoint_url> <token_or_'noauth'> <tool_name> <args_file_abs_path>
# 使用方式 2（dot-source）:
#   . .\mcp_call.ps1
#   Invoke-McpToolCall -EndpointUrl ... -Token ... -ToolName ... -ToolArgsFile ...

function Invoke-McpToolCall {
    param(
        [Parameter(Mandatory)][string]$EndpointUrl,
        [Parameter(Mandatory)][string]$Token,
        [Parameter(Mandatory)][string]$ToolName,
        [Parameter(Mandatory)][string]$ToolArgsFile
    )

    $ToolArgsJson = [System.IO.File]::ReadAllText($ToolArgsFile).Trim()

    $authHeader = if ($Token -and $Token -ne 'noauth') { "Authorization: Bearer $Token" } else { "X-Empty-Header: 1" }

    $initBody = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"clientInfo":{"name":"t","version":"1"}}}'
    $initFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($initFile, $initBody)

    $initOut = [System.IO.Path]::GetTempFileName()
    $initHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $initOut -D $initHdr -H $authHeader -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -X POST --data-binary "@$initFile" $EndpointUrl | Out-Null

    $statusLine = (Get-Content $initHdr | Where-Object { $_ -match '^HTTP/' } | Select-Object -First 1)
    if ($statusLine -notmatch '\s200\s?') {
        Write-Host "INIT FAIL"
        Get-Content $initHdr
        Get-Content $initOut
        return
    }

    $sidLine = (Get-Content $initHdr | Where-Object { $_ -match '^(?i)Mcp-Session-Id:' } | Select-Object -First 1)
    $sessionId = ($sidLine -split ':\s*',2)[1].Trim()

    $notifBody = '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    $notifFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($notifFile, $notifBody)
    & curl.exe -s -o $null -H $authHeader -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$notifFile" $EndpointUrl | Out-Null

    $callPayload = '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"' + $ToolName + '","arguments":' + $ToolArgsJson + '}}'
    $callFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($callFile, $callPayload)

    $callOut = [System.IO.Path]::GetTempFileName()
    $callHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $callOut -D $callHdr -H $authHeader -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$callFile" $EndpointUrl | Out-Null

    $callStatus = (Get-Content $callHdr | Where-Object { $_ -match '^HTTP/' } | Select-Object -First 1)
    Write-Host "TOOL_CALL_STATUS: $callStatus"
    Write-Host "TOOL_CALL_BODY:"
    Get-Content $callOut

    Remove-Item -Force $initOut, $initHdr, $callOut, $callHdr, $initFile, $notifFile, $callFile -ErrorAction SilentlyContinue
}

# 兼容 CLI 模式（原 mcp_call.ps1 用法）
if ($MyInvocation.InvocationName -ne '.' -and $args.Count -ge 4) {
    Invoke-McpToolCall -EndpointUrl $args[0] -Token $args[1] -ToolName $args[2] -ToolArgsFile $args[3]
}
