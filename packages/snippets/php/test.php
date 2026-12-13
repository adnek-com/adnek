<?php
// Self-test: php test.php (needs the curl extension). This file plays three roles: the runner, the ingest endpoint
// (php -S with this file as router) and the app that fails (child processes).

$log = sys_get_temp_dir() . '/adnek-php-test.log';

if (PHP_SAPI === 'cli-server') { // ingest endpoint at /<mode>/
    $n = is_file($log) ? count(file($log)) : 0;
    $mode = explode('/', $_SERVER['REQUEST_URI'])[1];
    $body = json_decode(file_get_contents('php://input'), true);
    file_put_contents($log, json_encode([
        'mode' => $mode,
        'path' => $_SERVER['REQUEST_URI'],
        'auth' => getallheaders()['Authorization'] ?? '',
        'body' => $body,
    ]) . "\n", FILE_APPEND);
    // uncaught: the first request gets 503 (retried); split: 413 unless the batch has two events; props: a 400 with
    // a body the snippet cannot use; else 202
    http_response_code(match ($mode) {
        'uncaught' => $n === 0 ? 503 : 202,
        'split' => count($body) === 2 ? 202 : 413,
        'props' => 400,
        default => 202,
    });
    echo $mode === 'props' ? '{"invalid":"not a list"}' : '';
    return true;
}

if (($argv[1] ?? '') === 'props') { // props of every type, then a 400 the snippet cannot read: no warning, no throw
    require __DIR__ . '/adnek.php';
    set_error_handler(function (int $no, string $msg) {
        echo "WARNING: $msg\n";
        return true;
    });
    adnek_init(['endpoint' => $argv[2], 'token' => 'adks_test', 'site' => 7]);
    adnek_capture(new RuntimeException('props'), true, [
        'int' => 42, 'bool' => true, 'none' => null, 'list' => [1, 2], 'obj' => (object) ['a' => str_repeat('x', 300)],
        'res' => STDIN, 'bad key' => 'x', 0 => 'y', 'float' => 1.5,
    ]);
    echo "captured\n";
    exit;
}

if (($argv[1] ?? '') === 'proxy') { // a forged X-Forwarded-For entry, then the ones the trusted proxies appended
    require __DIR__ . '/adnek.php';
    adnek_init(['endpoint' => $argv[2], 'token' => 'adks_test', 'site' => 7, 'trust_proxy' => true]);
    $_SERVER += ['HTTP_HOST' => 'shop.example.com', 'REQUEST_URI' => '/', 'REMOTE_ADDR' => '10.0.0.2'];
    $_SERVER['HTTP_X_FORWARDED_FOR'] = '203.0.113.66, 198.51.100.1';
    adnek_capture(new RuntimeException('one proxy'));
    $GLOBALS['adnek']['o']['trust_proxy'] = 2;
    $_SERVER['HTTP_X_FORWARDED_FOR'] = '203.0.113.66, 198.51.100.7, 10.0.0.1';
    adnek_capture(new RuntimeException('two proxies'));
    exit;
}

if (($argv[1] ?? '') === 'split') { // three exceptions, each batch above two events is too large
    require __DIR__ . '/adnek.php';
    adnek_init(['endpoint' => $argv[2], 'token' => 'adks_test', 'site' => 7]);
    foreach (['a', 'b', 'c'] as $m) {
        adnek_capture(new RuntimeException($m));
    }
    exit;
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
    adnek_test_fail('secret-arg');
}

function adnek_test_fail(string $secret): void
{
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
foreach (['uncaught', 'fatal', 'split', 'proxy', 'props'] as $mode) {
    $out = [];
    exec(escapeshellarg(PHP_BINARY) . ' -d zend.exception_ignore_args=0 -d zend.exception_string_param_max_len=15 ' . escapeshellarg(__FILE__) . " $mode " . escapeshellarg("$endpoint$mode/") . ' 2>&1', $out, $code);
    $outs[$mode] = implode("\n", $out);
}
proc_terminate($server);

$by = [];
foreach (file($log) as $l) {
    $r = json_decode($l, true);
    $by[$r['mode']][] = $r;
}
$reqs = [...$by['uncaught'], ...$by['fatal']];
// uncaught: 503, then retried; fatal: 202
count($reqs) === 3 || $fail('want 3 requests, got ' . count($reqs));
$reqs[0]['body'] === $reqs[1]['body'] || $fail('503 not retried with the same batch'); // event ids included
$eids = array_column($reqs[1]['body'], 'eid');
count($eids) === 2 && $eids[0] !== $eids[1] || $fail('event ids ' . json_encode($eids));
preg_match('/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/', $eids[0]) || $fail('UUID v4 ' . $eids[0]);
[$caught, $uncaught] = $reqs[1]['body'];
$reqs[1]['path'] === '/uncaught/api/v1/ingest/events' && $reqs[1]['auth'] === 'Bearer adks_test' || $fail('path or token');
$caught['props'] === ['job' => 'import', 'message' => 'caught one', 'fatal' => '0'] || $fail('caught: ' . json_encode($caught));
$uncaught['name'] === 'RuntimeException' && $uncaught['props']['fatal'] === '1' || $fail('uncaught: ' . json_encode($uncaught));
$uncaught['url'] === 'http://shop.example.com/cart' || $fail('url ' . $uncaught['url']);
[$uncaught['ip'], $uncaught['ua'], $uncaught['release'], $uncaught['env']] === ['203.0.113.9', 'UA test', 'v1', 'production'] || $fail('request fields');
// PHP's trace format without call arguments, the previous exception as a block of its own
$lines = explode("\n", $uncaught['stack']);
str_starts_with($uncaught['stack'], 'RuntimeException: db down in ') || $fail('stack header: ' . $lines[0]);
preg_match('/^#0 .+test\.php\(\d+\): adnek_test_fail\(\)$/m', $uncaught['stack']) || $fail('frame: ' . $uncaught['stack']);
preg_match('/^#1 \{main\}$/m', $uncaught['stack']) || $fail('{main}: ' . $uncaught['stack']);
str_contains($uncaught['stack'], "\nCaused by: InvalidArgumentException: bad id in ") || $fail('previous: ' . $uncaught['stack']);
!str_contains($uncaught['stack'], 'secret-arg') || $fail('call argument sent: ' . $uncaught['stack']);
!str_contains(json_encode($reqs), 'sid=1') || $fail('cookie sent');
$fatal = end($reqs[2]['body']);
$fatal['name'] === 'FatalError' && str_contains($fatal['props']['message'], 'Allowed memory size') || $fail('fatal: ' . json_encode($fatal));
// split: 413 for all three, 413 for "a" alone (dropped), then "b" and "c" accepted
$split = array_map(fn ($r) => array_map(fn ($e) => $e['props']['message'], $r['body']), $by['split']);
$split === [['a', 'b', 'c'], ['a'], ['b', 'c']] || $fail('413 split: ' . json_encode($split));
$props = $by['props'][0]['body'][0]['props'];
[$props['int'], $props['bool'], $props['list'], $props['float'], strlen($props['obj'])] === ['42', 'true', '[1,2]', '1.5', 256]
    && array_keys($props) === ['int', 'bool', 'list', 'obj', 0, 'float', 'message', 'fatal'] || $fail('props: ' . json_encode($props));
count($by['props']) === 1 && $outs['props'] === 'captured' || $fail('props: ' . $outs['props']);
array_column($by['proxy'][0]['body'], 'ip') === ['198.51.100.1', '198.51.100.7'] || $fail('proxy: ' . json_encode($by['proxy']));
@unlink($log);
echo "ok\n";
