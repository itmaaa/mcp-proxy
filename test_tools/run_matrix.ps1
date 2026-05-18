# 矩阵测试 driver（独立版，所有逻辑 inline 避免 dot-source / 子进程问题）
$ErrorActionPreference = 'Continue'

$Endpoint = 'http://127.0.0.1:18993/mcp/'

function Invoke-McpToolCall {
    param(
        [string]$EndpointUrl,
        [string]$ToolName,
        [string]$ToolArgsFile
    )

    $ToolArgsJson = [System.IO.File]::ReadAllText($ToolArgsFile).Trim()

    $initBody = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"clientInfo":{"name":"t","version":"1"}}}'
    $initFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($initFile, $initBody)

    $initOut = [System.IO.Path]::GetTempFileName()
    $initHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $initOut -D $initHdr -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -X POST --data-binary "@$initFile" $EndpointUrl | Out-Null

    $sidLine = (Get-Content $initHdr | Where-Object { $_ -match '^(?i)Mcp-Session-Id:' } | Select-Object -First 1)
    if (-not $sidLine) {
        Write-Host "INIT FAIL (no session id)"
        Get-Content $initHdr
        Get-Content $initOut
        return
    }
    $sessionId = ($sidLine -split ':\s*', 2)[1].Trim()

    $notifBody = '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    $notifFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($notifFile, $notifBody)
    & curl.exe -s -o $null -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$notifFile" $EndpointUrl | Out-Null

    $callPayload = '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"' + $ToolName + '","arguments":' + $ToolArgsJson + '}}'
    $callFile = [System.IO.Path]::GetTempFileName()
    [System.IO.File]::WriteAllText($callFile, $callPayload)

    $callOut = [System.IO.Path]::GetTempFileName()
    $callHdr = [System.IO.Path]::GetTempFileName()
    & curl.exe -s -o $callOut -D $callHdr -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Mcp-Session-Id: $sessionId" -X POST --data-binary "@$callFile" $EndpointUrl | Out-Null

    $callStatus = (Get-Content $callHdr | Where-Object { $_ -match '^HTTP/' } | Select-Object -First 1)
    Write-Host "TOOL_CALL_STATUS: $callStatus"
    Write-Host "TOOL_CALL_BODY:"
    Get-Content $callOut -Raw

    Remove-Item -Force $initOut, $initHdr, $callOut, $callHdr, $initFile, $notifFile, $callFile -ErrorAction SilentlyContinue
}

$cases = @(
    @{id='B01'; tool='get_users_id';                 args='args_b01_users.json';                     note='1 path param'},
    @{id='B02'; tool='get_params_simple_compound';   args='args_b02_params.json';                    note='2 path params'},
    @{id='B03'; tool='get_params_simple_compound';   args='args_b03_params_special.json';            note='path special chars'},
    @{id='B04'; tool='get_users_id';                 args='args_b04_users_detail.json';              note='path + query'},
    @{id='B05'; tool='get_search';                   args='args_b05_search_basic.json';              note='string/int/bool query'},
    @{id='B06'; tool='get_search';                   args='args_b06_search_utf8.json';               note='utf8 + & in query'},
    @{id='B07'; tool='get_search';                   args='args_b07_search_array.json';              note='array query (form+explode)'},
    @{id='B08'; tool='get_header-test';              args='args_b08_header.json';                    note='in:header params'},
    @{id='B09'; tool='post_echo';                    args='args_b09_echo.json';                      note='POST body scalar'},
    @{id='B10'; tool='post_body-nested';             args='args_b10_nested.json';                    note='POST body nested via $ref'},
    @{id='B11'; tool='post_full_uid_items_kind';     args='args_b11_full.json';                      note='path+query+header+body all-in-one'},
    @{id='B12'; tool='get_optional';                 args='args_b12_optional_only_required.json';    note='optional absent'},
    @{id='B13'; tool='get_optional';                 args='args_b13_optional_missing_required.json'; note='required missing'},
    @{id='B14'; tool='post_echo';                    args='args_b14_echo_types.json';                note='body type preservation'},
    @{id='B15'; tool='post_enum-default';            args='args_b15_enum.json';                      note='enum + non-default value'},
    @{id='B16'; tool='get_search';                   args='args_b16_search_get_no_body.json';        note='GET no body'}
)

foreach ($c in $cases) {
    Write-Host ("=" * 24) "$($c.id)  $($c.tool)  ($($c.note))" ("=" * 24)
    $argPath = Join-Path $PSScriptRoot $c.args
    Invoke-McpToolCall -EndpointUrl $Endpoint -ToolName $c.tool -ToolArgsFile $argPath
    Write-Host ''
}
