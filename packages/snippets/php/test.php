<?php
// Self-test: php test.php (needs the curl extension). This file plays three roles: the runner, the ingest endpoint
// (php -S with this file as router) and the app that fails (child processes).

$log = sys_get_temp_dir() . '/adnek-php-test.log';

if (PHP_SAPI === 'cli-server') { // ingest endpoint: the first request gets 503 (retried), the rest 202
    $n = is_file($log) ? count(file($log)) : 0;
    file_put_contents($log, json_encode([
        'path' => $_SERVER['REQUEST_URI'],
        'auth' => getallheaders()['Authorization'] ?? '',
        'body' => json_decode(file_get_contents('php://input'), true),
    ]) . "\n", FILE_APPEND);
    http_response_code($n === 0 ? 503 : 202);
    return true;
}

if (in_array($argv[1] ?? '', ['uncaught', 'fatal'], true)) { // the failing app
    require __DIR__ . '/adnek.php';
    adnek_init(['endpoint' => $argv[2], 'token' => 'adks_test', 'site' => 7, 'release' => 'v1', 'env' => 'Production']);
    $_SERVER += ['HTTP_HOST' => 'shop.example.com', 'REQUEST_URI' => '/cart?token=secret', 'REMOTE_ADDR' => '203.0.113.9',
        'HTTP_USER_AGENT' => 'UA test', 'HTTP_COOKIE' => 'sid=1'];
    try {
        throw new LogicException('caught one');
    } catch (LogicException $e) {
        adnek_capture($e, true, ['job' => 'import']);
    }
    if ($argv[1] === 'fatal') {
        ini_set('memory_limit', '8M');
        str_repeat('x', 64 << 20); // Allowed memory size exhausted: E_ERROR, seen only at shutdown
    }
    throw new RuntimeException('db down', 0, new InvalidArgumentException('bad id'));
}

// runner
$fail = function (string $msg) {
    fwrite(STDERR, "FAIL: $msg\n");
    exit(1);
};
@unlink($log);
$sock = stream_socket_server('tcp://127.0.0.1:0');
$port = (int) substr(strrchr(stream_socket_get_name($sock, false), ':'), 1);
fclose($sock);
$null = PHP_OS_FAMILY === 'Windows' ? 'NUL' : '/dev/null';
$server = proc_open([PHP_BINARY, '-S', "127.0.0.1:$port", __FILE__], [['pipe', 'r'], ['file', $null, 'w'], ['file', $null, 'w']], $pipes);
for ($i = 0; $i < 50 && !@fsockopen('127.0.0.1', $port); $i++) {
    usleep(100000);
}
$endpoint = "http://127.0.0.1:$port/";
foreach (['uncaught', 'fatal'] as $mode) {
    exec(escapeshellarg(PHP_BINARY) . ' ' . escapeshellarg(__FILE__) . " $mode " . escapeshellarg($endpoint) . ' 2>&1', $out, $code);
}
proc_terminate($server);

$reqs = array_map(fn ($l) => json_decode($l, true), file($log));
// uncaught: 503, then retried; fatal: 202
count($reqs) === 3 || $fail('want 3 requests, got ' . count($reqs));
$reqs[0]['body'] === $reqs[1]['body'] || $fail('503 not retried with the same batch');
[$caught, $uncaught] = $reqs[1]['body'];
$reqs[1]['path'] === '/api/v1/ingest/events' && $reqs[1]['auth'] === 'Bearer adks_test' || $fail('path or token');
$caught['props'] === ['job' => 'import', 'message' => 'caught one', 'fatal' => '0'] || $fail('caught: ' . json_encode($caught));
$uncaught['name'] === 'RuntimeException' && $uncaught['props']['fatal'] === '1' || $fail('uncaught: ' . json_encode($uncaught));
$uncaught['url'] === 'http://shop.example.com/cart' || $fail('url ' . $uncaught['url']);
[$uncaught['ip'], $uncaught['ua'], $uncaught['release'], $uncaught['env']] === ['203.0.113.9', 'UA test', 'v1', 'production'] || $fail('request fields');
str_contains($uncaught['stack'], 'bad id') || $fail('previous exception missing from the stack');
!str_contains(json_encode($reqs), 'sid=1') || $fail('cookie sent');
$fatal = end($reqs[2]['body']);
$fatal['name'] === 'FatalError' && str_contains($fatal['props']['message'], 'Allowed memory size') || $fail('fatal: ' . json_encode($fatal));
@unlink($log);
echo "ok\n";
