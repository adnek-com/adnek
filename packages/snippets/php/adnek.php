<?php
// Reports uncaught exceptions and fatal errors of a PHP app to adnek (POST /api/v1/ingest/events with a secret ingest
// token). Needs the curl extension; copy this file into your project. MIT licence.
//
//   require __DIR__ . '/adnek.php';
//   adnek_init(['endpoint' => 'https://analytics.example.com', 'token' => getenv('ADNEK_TOKEN'), 'site' => 1,
//               'release' => getenv('GIT_SHA') ?: null, 'env' => 'production']);
//   adnek_capture($e, true, ['job' => 'import']); // a caught exception, by hand
//
// Events are collected during the request and sent in one batch at shutdown, after the response went out where
// fastcgi_finish_request() exists (PHP-FPM); 2 s timeout, 429/5xx retried twice, a 400 drops only the invalid events, a 413 splits the batch.
// Options: endpoint, token, site, release, env, trust_proxy (behind your own proxy: visitor IP from the X-Forwarded-For
// entry it appended, the rightmost; a number counts proxies that append, e.g. 2 for CDN + load balancer), url (of
// errors outside a request, default http://<host name>/).

function adnek_init(array $options): void
{
    $GLOBALS['adnek'] = ['o' => $options, 'events' => []];
    $previous = set_exception_handler(function (Throwable $e) use (&$previous) {
        adnek_capture($e, false);
        if ($previous) {
            $previous($e);
            return;
        }
        // PHP's default: log the error, answer 500.
        error_log('PHP Fatal error:  Uncaught ' . $e);
        if (!headers_sent()) {
            http_response_code(500);
        }
    });
    register_shutdown_function(function () {
        $err = error_get_last();
        if ($err && in_array($err['type'], [E_ERROR, E_PARSE, E_CORE_ERROR, E_COMPILE_ERROR], true)) {
            adnek_event('FatalError', $err['message'], $err['file'] . ':' . $err['line'], false, []);
        }
        adnek_flush();
    });
}

function adnek_capture(Throwable $e, bool $handled = true, array $props = []): void
{
    try {
        adnek_event(get_class($e), $e->getMessage(), adnek_stack($e), $handled, $props);
    } catch (Throwable $ignored) {
        // never break the app
    }
}

// The trace in PHP's format ("#0 /app/src/Cart.php(42): Cart->total()", then "#n {main}") with empty parentheses:
// (string) $e and getTraceAsString() carry the call arguments (personal data, secrets) unless
// zend.exception_ignore_args=1. Previous exceptions follow as "Caused by: <class>: <message>" blocks (max 5).
function adnek_stack(Throwable $e): string
{
    $s = '';
    for ($d = 0; $e && $d <= 5; $e = $e->getPrevious(), $d++) {
        $s .= ($d ? "\nCaused by: " : '') . get_class($e) . ': ' . $e->getMessage()
            . ' in ' . $e->getFile() . ':' . $e->getLine() . "\nStack trace:";
        $trace = $e->getTrace();
        foreach ($trace as $i => $f) {
            $at = isset($f['file']) ? $f['file'] . '(' . ($f['line'] ?? 0) . ')' : '[internal function]';
            $s .= "\n#$i $at: " . ($f['class'] ?? '') . ($f['type'] ?? '') . $f['function'] . '()';
        }
        $s .= "\n#" . count($trace) . ' {main}';
    }
    return $s;
}

function adnek_event(string $name, string $message, string $stack, bool $handled, array $props): void
{
    if (!isset($GLOBALS['adnek']) || count($GLOBALS['adnek']['events']) >= 50) {
        return;
    }
    $o = $GLOBALS['adnek']['o'];
    $cut = fn ($s, $n) => function_exists('mb_strcut') ? mb_strcut((string) $s, 0, $n, 'UTF-8') : substr((string) $s, 0, $n);
    // Props as the collector takes them: valid keys, strings; null and resources are skipped, arrays and objects sent
    // as JSON (cut like every value).
    $json = fn ($v) => json_encode($v, JSON_INVALID_UTF8_SUBSTITUTE | JSON_UNESCAPED_SLASHES);
    $p = [];
    foreach ($props as $k => $v) {
        $v = is_bool($v) ? ($v ? 'true' : 'false')
            : (is_scalar($v) ? (string) $v : (is_array($v) || is_object($v) ? $json($v) : false));
        if (count($p) < 28 && is_string($v) && preg_match('/^[\w.-]{1,64}$/', (string) $k)) {
            $p[$k] = $cut($v, 256);
        }
    }
    $p['message'] = $cut($message, 256);
    $p['fatal'] = $handled ? '0' : '1';
    $ev = [
        'site' => $o['site'] ?? null, 'type' => 'exception', 'name' => $cut($name, 200), 'props' => $p,
        'stack' => $cut($stack, 16384), 'ts' => (int) (microtime(true) * 1000),
        'url' => $o['url'] ?? 'http://' . strtolower(gethostname()) . '/',
        'eid' => adnek_uuid4(), // kept across retries: the server stores the event once
    ];
    if (!empty($o['release'])) {
        $ev['release'] = $cut($o['release'], 64);
    }
    if (!empty($o['env'])) {
        $ev['env'] = $cut(strtolower($o['env']), 32);
    }
    $s = $_SERVER;
    if (isset($s['HTTP_HOST'], $s['REQUEST_URI'])) {
        $https = !empty($s['HTTPS']) && $s['HTTPS'] !== 'off';
        $ev['url'] = $cut(($https ? 'https' : 'http') . '://' . $s['HTTP_HOST'] . strtok($s['REQUEST_URI'], '?#'), 2048);
        $ip = $s['REMOTE_ADDR'] ?? null;
        // Entries left of the ones the trusted proxies appended come from the client and can be forged.
        $fwd = explode(',', (string) ($s['HTTP_X_FORWARDED_FOR'] ?? ''));
        $fwd = array_values(array_filter(array_map('trim', $fwd), 'strlen'));
        if (!empty($o['trust_proxy']) && $fwd) {
            $ip = $fwd[max(0, count($fwd) - (int) $o['trust_proxy'])]; // true counts as 1
        }
        $ev['ip'] = $ip;
        $ev['ua'] = $s['HTTP_USER_AGENT'] ?? null;
        if (($s['HTTP_DNT'] ?? '') === '1' || ($s['HTTP_SEC_GPC'] ?? '') === '1') {
            $ev['dnt'] = true; // honoured as in the browser
        }
    }
    $GLOBALS['adnek']['events'][] = array_filter($ev, fn ($v) => $v !== null);
}

function adnek_uuid4(): string
{
    $b = random_bytes(16);
    $b[6] = chr(ord($b[6]) & 0x0f | 0x40);
    $b[8] = chr(ord($b[8]) & 0x3f | 0x80);
    return vsprintf('%s%s-%s-%s-%s-%s%s%s', str_split(bin2hex($b), 4));
}

function adnek_flush(): void
{
    $batch = $GLOBALS['adnek']['events'] ?? [];
    $GLOBALS['adnek']['events'] = [];
    if (!$batch || !function_exists('curl_init')) {
        return;
    }
    if (function_exists('fastcgi_finish_request')) {
        fastcgi_finish_request(); // the visitor does not wait for the report
    }
    try {
        adnek_post(array_values($batch));
    } catch (Throwable $ignored) {
        // a bad endpoint option: never break the app
    }
}

// Sends one batch: 429/5xx retried twice, a 400 drops the invalid events and resends the rest, a 413 sends each half
// (a single event that is still too large is dropped).
function adnek_post(array $batch): void
{
    $o = $GLOBALS['adnek']['o'];
    for ($attempt = 0; $batch && $attempt <= 2; $attempt++) {
        $ch = curl_init(rtrim($o['endpoint'], '/') . '/api/v1/ingest/events');
        curl_setopt_array($ch, [
            CURLOPT_POST => true,
            CURLOPT_POSTFIELDS => json_encode($batch, JSON_INVALID_UTF8_SUBSTITUTE | JSON_UNESCAPED_SLASHES),
            CURLOPT_HTTPHEADER => ['Authorization: Bearer ' . $o['token'], 'Content-Type: application/json'],
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => 2,
        ]);
        $body = curl_exec($ch);
        $status = curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
        if ($status === 413 && count($batch) > 1) {
            $half = intdiv(count($batch), 2);
            adnek_post(array_slice($batch, 0, $half));
            adnek_post(array_slice($batch, $half));
            return;
        }
        if ($status === 400) {
            $problem = json_decode((string) $body, true); // the server's list, or anything a proxy answered
            $bad = is_array($problem['invalid'] ?? null) ? array_column($problem['invalid'], 'index') : [];
            $bad = array_filter($bad, 'is_int');
            $rest = array_values(array_diff_key($batch, array_flip($bad)));
            if (count($rest) === count($batch)) {
                return;
            }
            $batch = $rest;
            $attempt--;
            continue;
        }
        if ($status && $status !== 429 && $status < 500) {
            return; // accepted, or 401 / 413 of one event: dropped
        }
        if ($attempt < 2) {
            usleep(500000 << $attempt); // 0.5 s, 1 s
        }
    }
}
