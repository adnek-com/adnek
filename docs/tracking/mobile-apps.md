# Mobile and desktop apps

This page is for app developers who want analytics and crash reports for an iOS, Android, Flutter, React Native or
desktop app. An app SDK sends screens, events, installs, updates and errors to the same collector as websites
(`POST /api/event`); adnek shows them in the usual reports and in its own **App** reports (versions, active users,
installs and updates, crashes with their stack traces). The last section is the wire protocol for SDK authors.

## Add an app

1. Choose **Add app…** in the switcher (API: `POST /api/v1/sites` with `"kind": "app"`). As the domain, enter the app
   id: the iOS bundle id or the Android package name, such as `com.example.shop`. Upper-case letters become
   lower-case; underscores are allowed (`com.example.my_app`).
2. If the iOS and Android ids differ, add the second id under Settings › Privacy › Allowed hosts. Add the web host
   there too if you ship a Flutter or React Native web build. Both platforms then report into one app, and the
   dimension `platform` tells them apart.
3. Add the SDK for your platform ([SDKs](#sdks)) and start it with your instance URL and the app's id (`siteId`).
   After *Add app*, adnek shows the Flutter setup code and links to all four SDK repositories (**View on GitHub ↗**);
   the API returns the Flutter code too (`snippet` with `snippet_kind: "flutter"` from `createSite` and
   `GET /api/v1/sites/{id}/tracking-host`). Flutter:

   ```yaml
   # pubspec.yaml
   dependencies:
     adnek_flutter:
       git:
         url: https://github.com/adnek-com/adnek-flutter.git
         ref: v0.1.1
   ```

   ```dart
   // main.dart, before runApp
   await Adnek.init(const AdnekConfig(endpoint: 'https://analytics.example.com', siteId: 7));
   Adnek.captureErrors();
   ```

   For Android, iOS and React Native, follow the quick start in the SDK's repository.
4. Start the app and check Realtime. Screens show as pageviews with an `app://` URL.

A new app starts with the features App reports, Funnels, Behavior, Internal search and Insights. Data collection never
depends on them: change them later under Settings › Features.

## SDKs

All four SDKs speak the same protocol, share method names and are at version 0.1.1. Package registries (Maven
Central, pub.dev, npm) follow; until then install from the Git tag:

| SDK | Platforms | Install (0.1.1) | Source |
|---|---|---|---|
| Flutter `adnek_flutter` | iOS, Android, web, macOS, Windows, Linux (pure Dart) | `pubspec.yaml`: git dependency with `ref: v0.1.1` (below) | [adnek-flutter](https://github.com/adnek-com/adnek-flutter) |
| Android `com.adnek:adnek-android` | Android 6+ (Kotlin, Java) | JitPack: `maven("https://jitpack.io")` and `implementation("com.github.adnek-com:adnek-android:v0.1.1")` | [adnek-android](https://github.com/adnek-com/adnek-android) |
| iOS/macOS `Adnek` | iOS 15+, macOS 12+ (Swift) | Swift Package Manager: `https://github.com/adnek-com/adnek-ios`, from `0.1.1` | [adnek-ios](https://github.com/adnek-com/adnek-ios) |
| React Native `@adnek/react-native` | Expo Go, Expo dev builds, bare React Native, react-native-web (pure TypeScript) | `npm install github:adnek-com/adnek-react-native#v0.1.1` plus `@react-native-async-storage/async-storage` | [adnek-react-native](https://github.com/adnek-com/adnek-react-native) |

Each repository's README has the quick start, consent handling, what is stored on the device and the answers for
the App Store privacy labels and Google Play's data safety form. The Android and iOS SDKs also capture native
crashes; the Flutter and React Native SDKs capture Dart and JavaScript errors.

An SDK queues events on the device and sends them in batches, at the latest when the app goes to the background, and
retries with backoff after network errors (the Android and iOS SDKs, and the React Native SDK with NetInfo, also send as soon as the network returns). It
persists the queue, so events survive an app restart.

### Feature × SDK

A method that exists in several SDKs has the same name (in each platform's spelling) and sends the same data. Some
features exist only where the platform offers them or where the missing ones need more work. ✓ = available,
✗ = not available.

| Feature | Android | iOS / macOS | Flutter | React Native |
|---|---|---|---|---|
| Start | ✓ `init(context, config)` | ✓ `start(_:)` | ✓ `init(config)` | ✓ `init(config)` |
| Config `appId`, `debug`, `dryRun` | ✓ | ✓ (`appID`) | ✓ | ✓ |
| Config `appVersion`, `appBuild` | ✗ | ✗ | ✗ | only React Native, because Expo Go and apps without `expo-application` or `react-native-device-info` cannot read them |
| Config `storage` | ✗ | ✗ | ✗ | only React Native, for web bundlers other than Metro (an AsyncStorage-compatible store) |
| `trackScreen(name, path)` | ✓ | ✓ | ✓ | ✓ |
| Automatic screen views | ✓ `trackActivities` (activities), a Compose Navigation snippet | ✓ SwiftUI `.adnekScreen` | ✓ `AdnekNavigatorObserver` (Navigator, go_router) | ✓ `useAdnekNavigation`, `useAdnekExpoRouter`, `createNavigationTracker` |
| `trackEvent`, `trackGoal`, `trackSearch`, `trackOutlink`, `trackDownload` | ✓ | ✓ | ✓ | ✓ |
| `trackContentImpression`, `trackContentInteraction` | ✓ | ✓ | ✓ | ✓ |
| `trackProductView`, `trackCartUpdate`, `trackOrder` | ✓ | ✓ | ✓ | ✓ |
| `setDimension(key, value)` | ✓ | ✓ `setDimension(_:value:)` | ✓ | ✓ |
| `trackDeepLink(url)` | ✓ | ✓ | ✓ | ✓, also with the `Linking.getInitialURL()` promise (only React Native, because the launch link arrives asynchronously there) |
| Install and update events | ✓ automatic | ✓ automatic | ✓ automatic | ✓ automatic |
| Handled errors | ✓ `trackException` | ✓ `trackException` (`trackError` before 0.1.1, deprecated) | ✓ `trackException` | ✓ `trackException` |
| Uncaught errors | ✓ JVM exceptions (`captureCrashes`, on by default) | ✓ Objective-C exceptions and fatal signals (`captureCrashes`, opt-in) | ✓ Dart errors (`captureErrors()`) | ✓ JavaScript errors (`captureErrors()`) |
| Native crashes | ✓ JVM only, no NDK crashes | ✓ | ✗ only Dart errors: native crashes need a native plugin | ✗ only JavaScript errors: the package has no native code |
| React error boundary | ✗ | ✗ | ✗ | only React Native (`AdnekErrorBoundary`), because it is a React component |
| `setConsent`, `setOptOut`, `setUserId` | ✓ | ✓ (`setUserID`) | ✓ | ✓ |
| Read consent and opt-out | ✓ `hasConsent`, `isOptedOut` | ✓ `hasConsent`, `isOptedOut` | ✓ `hasConsent`, `optedOut`, `visitorId` | ✓ `hasConsent()`, `isOptedOut()` (asynchronous: the stored state loads asynchronously) |
| `webViewUrl(url)` (cross-domain hand-off into a web view, consent only) | ✓ | ✓ `webViewURL(_:)` | ✓ | ✓ |
| `flush()` | ✓ | ✓ (`async`) | ✓ | ✓ |
| `dispose()` | ✗ | ✗ | only Flutter (tests, hot restart) | ✗ (a new `init` replaces the instance) |
| Offline queue, batching, retries, clock correction | ✓ | ✓ | ✓ | ✓ |
| Send when the network returns | ✓ | ✓ | ✗ needs a native plugin, later | ✓ with the optional `@react-native-community/netinfo` |
| Network type (`app.network_type`) | ✓ | ✓ | ✗ needs a native plugin, later | ✓ with the optional `@react-native-community/netinfo` (React Native has no network API of its own) |
| Play install referrer (the install's campaign) | ✓ with the optional `com.android.installreferrer:installreferrer` library in the app | ✗ iOS has no install referrer | ✗ needs a native plugin, later | ✗ needs a native module, later |

No SDK reads advertising or device ids, and none uploads symbol files yet. Only the Android SDK reads an install
referrer: Google Play's, once on the first launch, and only its campaign parameters (`utm_*`, `mtm_*`, `pk_*`).

## What apps show

- **The usual reports.** Screens are stored as pageviews with an `app://` URL, so Pages (labelled Screens on
  apps), Transitions, Paths, Funnels, Goals, Segments and the Explorer work unchanged. Devices and operating systems come
  from the app context, not from a browser user agent; the browser stays empty for native apps.
- **App › Versions:** visits, visitors and crash-free shares per `app_version`, platform and network type. Below the key
  figures: the active users, DAU, WAU, MAU and stickiness (DAU / MAU), with their trend.
- **App › Installs and updates:** `installs` and `updates` over time, by app version and platform. An install takes
  the campaign of the deep link it was opened with; on Android, without one, the campaign of Google Play's install
  referrer (`utm_*` of the store link; Play's organic default counts as no campaign). So Sources and Campaigns show
  where installs came from.
- **App › Crashes:** exception groups (one per error and place in the code), how often each occurred, crashes,
  affected visitors and the latest stack trace.
- **In-app purchases and subscriptions:** orders in the store's currency are converted to the app's currency;
  subscription starts, trials, renewals, cancellations and refunds follow the [subscription events](subscriptions.md)
  and fill Conversions › Subscriptions (feature *Subscriptions*). The stores can send them directly:
  [store notifications](#store-notifications).

Catalog additions (`GET /api/v1/catalog`, MCP `get_catalog`):

| Id | Kind | Meaning |
|---|---|---|
| `app_version`, `app_build`, `platform` | visit-level dimensions | From the app context of the visit's first event; empty for websites |
| `network_type` | event-level dimension | `wifi`, `cellular`, `ethernet`, `other` or `offline`: the connection when the action happened (it can change within a visit, so it does not combine with visit-level metrics such as `bounce_rate`); empty for websites and SDKs that do not send it |
| `exception_type`, `exception_fingerprint`, `exception_release`, `exception_source` | event-level dimensions | The exception type, its group, its release (the app version unless the SDK sent one) and `app`; breakdowns read only exceptions |
| `installs`, `updates` | metrics | First launches after an install or an update |
| `exceptions`, `crashes` | metrics | Reported errors; crashes are the fatal ones. Counted when they happen (per action), so they do not combine with visit-level metrics such as `bounce_rate` |
| `crash_free_visits`, `crash_free_visitors` | metrics (percent) | Share of visits or visitors without a crash |
| `dau`, `wau`, `mau` | metrics | Active users: distinct visitors with an action on a day (DAU), in the 7 days (WAU) or the 30 days (MAU) up to it; the windows reach before the period's start. A row of several days (week, month, the whole period) shows the average over its days. With consent they count installs; cookieless app visitors are launches, so WAU and MAU over-count. They combine with each other, filters and the intervals day, week and month, not with dimensions. Websites can query them too |
| `stickiness` | metric (percent) | DAU / MAU: the sum of the daily active visitors divided by the sum of the monthly ones over the row's days. Meaningful with consent |

The exception groups of a period with their counts, releases and triage state: `GET /api/v1/sites/{id}/error-groups`
or the MCP tool `list_error_groups` (or a query with the dimensions `exception_fingerprint` and `exception_type` and the
metrics `exceptions`, `crashes` and `visitors`). One group with its latest stack trace:
`GET /api/v1/sites/{id}/exceptions/{fingerprint}` (permission `stats:read`) or the MCP tool `get_exception`. Both
return the type, the latest message, whether it was fatal, the stack sample with its app version, the release, `first_seen`
and `last_seen`, read from the last 90 days: a group without exceptions in that time answers 404. A group can be
resolved (optionally in an app version) or ignored ([API](../api.md)); alerts can report new groups.

## Store notifications

The App Store and Google Play can send every change of a subscription to adnek directly, so starts, renewals,
cancellations and refunds count even when the app is not opened. Turn them on per app under Settings › Tracking &
snippets › Stores (permission `sites:manage`; API: `PUT /api/v1/sites/{id}/store-endpoints/{store}` with `store` `apple` or
`google`). Each store gets its own URL with a secret token, shown once; *New URL* replaces it, *Pause* and *Delete*
stop it (both answer `404` from then on). Every change is audited. adnek checks every notification before it counts:

- **App Store Server Notifications (Version 2).** Enter the URL in App Store Connect › App Information as the
  Production Server URL. adnek verifies the signed payload and the transaction in it against Apple's certificate
  chain up to Apple Root CA - G3 and accepts only the app's bundle id (its domain or an allowed host). Sandbox and
  `TEST` notifications are confirmed (*Last notification*) but not counted.
- **Google Play real-time developer notifications.** In Google Cloud, create a Pub/Sub push subscription on the topic
  that Play Console › Monetization setup names, with the URL as push endpoint and authentication on; leave the
  audience empty (it is then the URL). Enter the push subscription's service account e-mail in adnek: it is required,
  because anyone can get a Google token for any URL. adnek verifies Google's OIDC token (issuer Google, audience the
  URL, the service account's verified e-mail) and the package name; an endpoint without a service account refuses
  every notification until one is set (the app warns about such an endpoint under Store notifications). Test
  notifications are confirmed, not counted.

| Notification | adnek event |
|---|---|
| App Store `SUBSCRIBED` | `trial_started` for a free trial offer, else `subscription_started` |
| App Store `DID_RENEW` | `trial_converted` for the first renewal after a free trial, else `subscription_renewed` |
| App Store `DID_CHANGE_RENEWAL_STATUS` / `AUTO_RENEW_DISABLED` | `subscription_cancelled` (not during a free trial) |
| App Store `EXPIRED` / `BILLING_RETRY` | `subscription_cancelled` (the payment kept failing) |
| App Store `REFUND` | `subscription_refunded` |
| Play `SUBSCRIPTION_PURCHASED` | `subscription_started` |
| Play `SUBSCRIPTION_RENEWED`, `SUBSCRIPTION_RECOVERED` | `subscription_renewed` |
| Play `SUBSCRIPTION_CANCELED` | `subscription_cancelled` |
| Play `SUBSCRIPTION_REVOKED` | `subscription_refunded` |

Other notifications (grace periods, billing retries, price changes, offers, an expiry after a cancellation) change no
figure and are only confirmed. The events are [subscription events](subscriptions.md) with `plan` = the product id
and the time of the notification:

- **Amounts.** App Store events carry the transaction's price and currency, and `interval` from the period the
  transaction covers (none for periods such as six months). **Play notifications carry no amount and no trial flag**:
  only a purchase token. Play subscriptions therefore count, but their revenue and MRR need the amounts from the app
  or your backend (the subscription events with `amount`), until adnek reads them from the Play Developer API; a Play
  free trial counts as a start.
- **Users.** An App Store event carries the transaction's `appAccountToken` as user id (`uid`, with consent). Set it
  in the app to the user id you pass to `setUserId`, and only for users who consented: then the store's events join
  that user's visits (with Privacy › Keep user IDs). Play notifications carry no account id, so they join nobody.
- **Visits.** The notifications come from the stores' servers, not from a device, so like other backend events they
  count as one cookieless visitor per day without location or device. In consent mode *required* only App Store
  events with an `appAccountToken` count.
- **Duplicates.** Each notification counts once: adnek remembers its id (Apple's `notificationUUID`, Pub/Sub's
  `messageId`) for 30 days and answers a resent one `200`. When adnek cannot queue the event it answers `503` and the
  store sends the notification again later. A notification more than 23 hours old counts at the time it arrives.

## Counting visitors

Apps follow their consent mode ([privacy and compliance](../privacy-and-compliance.md)):

- **Without consent** (the default) the SDK keeps a random id in memory for each app launch and stores nothing on the
  device. The collector never stores this id. It derives the visitor from it with a secret key that changes every day.
  So in cookieless mode, **visitors count app launches per day**: someone who opens the app three times counts as
  three visitors. Sessions and crash-free visits are not affected.
- **With consent** (`setConsent(true)` in the SDK) the SDK keeps a random install id and sends it, as the browser
  tracker does on the web. Visitors then count installs. Apps in consent mode *cookieless* ignore consent. Apps in
  mode *required* drop events without it.

## Privacy

- The collector anonymises the IP address as for websites and never stores the raw address. It applies the app's
  exclusions, Do Not Track handling and rate limits to apps too.
- **Error texts are scrubbed** before they reach the queue. The exception type, its message and the stack trace lose
  control, bidi and zero-width characters. E-mail addresses become `<email>`, IPv4 and IPv6 addresses become
  `<ip>`, and stand-alone runs of 8 or more digits (phone, account or card numbers) become `<num>`. Frame addresses
  (`0x…`, Dart's `abs`/`virt` offsets), qualified names such as `Foo::bar` and digits inside identifiers are kept,
  so traces still group and can be symbolicated. This is pattern-based, so do
  not put user data into exception messages.
- Stack traces are stored once per exception group and app version (the latest wins). The app's retention period
  removes them together with its events. Deleting the app deletes them too.
- The MCP server marks exception texts as untrusted data, like page titles.

## Wire protocol v1 (for SDK authors)

Apps use `POST /api/event` with one event object or an array of 1–50 ([server-side tracking](server-side.md) has
the common fields). The body may be at most 64 KiB; on `413`, split the batch. App events add the following.

**User agent.** `adnek-<sdk>/<version> (<os> <os_version>; <device>) <app id>/<app version>`, e.g.
`adnek-flutter/0.1.0 (Android 15; Pixel 8) com.example.shop/2.4.1`. The collector uses it for the bot check (only
the part before ` (` counts) and as visitor input when no `vid` is sent.

**Screens** are `pageview` events with `url` = `app://<app id>/<screen path>` and `title` = the screen name. The path
is lower-case with `/` between segments, e.g. `app://com.example.shop/checkout/payment`. Only apps (kind `app`)
accept `app://` URLs, and the app id must be the app's domain or an allowed host. Apps also accept `http(s)`
URLs (Flutter web). For a deep link or campaign, the first screen after it carries the link's query string
(`utm_*`, `mtm_*`), and the visit gets that campaign.

**Fields on every app event:**

| Field | Type | Rule |
|---|---|---|
| `ts` | integer | Client time of the event in Unix milliseconds, set when the event happens. After the `sent` correction, a time later than the server's counts as now, and events older than **24 hours** are dropped (reason `stale`). Without `ts` the server time counts. |
| `sent` | integer | The client clock in Unix milliseconds at the moment the request is sent: set at send time, never when queuing, the same on every event of one request. If the server clock differs from it by 60 seconds or more, the collector moves `ts` by that difference (rounded to whole minutes), so a device clock that is off (set by hand, reset after a dead battery) keeps correct times. Ignored without `ts` and when not positive. Limit: a clock changed between the event and the upload cannot be detected. |
| `app` | object | The app context: `version` (≤ 32), `build` (≤ 32), `platform` (`ios`, `android`, `web`, `macos`, `windows`, `linux`), `os` (≤ 32), `os_version` (≤ 32), `device` (model, ≤ 64), `device_type` (`mobile`, `tablet`, `desktop`, `tv`), `network_type` (`wifi`, `cellular`, `ethernet`, `other`, `offline`: the connection when the event happened, so set per event, not per launch), `sdk` (`<name>/<version>`, e.g. `flutter/0.1.1`: the name `a-z`, `0-9` and `-`, the version starting with a digit, then letters, digits, `.`, `+` and `-`, ≤ 32; stored per event and listed by the MCP tool `verify_install` and as the dimension `sdk`; another value is left out, the event is kept). Leave out unknown values; unknown keys are ignored. Websites' events ignore the object. |
| `vid` | string | 16 lowercase hex characters: per launch and in memory only without consent, the persisted install id with `consent: true`. |
| `eid` | string | A random UUID v4 per event (canonical form, e.g. `3b241101-e2bb-4255-8caf-4136c566a962`), created when the event is queued and kept with it, so a retry sends the same value. See [retries and duplicates](#retries-and-duplicates). Other values are ignored. |

**Event types:**

| Type | Payload | Notes |
|---|---|---|
| `app_install` | optional `props.install_referrer` | Once, on the first launch after an install. Passive: no action, does not change the bounce rate. Send it together with the first event of the launch and with that event's `url` (a deep link's campaign included): an event with a new campaign starts a new visit, so an install sent ahead of the campaign screen would lose its campaign. `props.install_referrer` carries the campaign parameters of the store's install referrer (Android: Google Play's, e.g. `utm_source=newsletter&utm_campaign=spring`): without a campaign in `url` the install, and the visit it starts, take that campaign. Play's value for installs without a campaign link (`utm_source=google-play&utm_medium=organic`) counts as none; the prop is never stored. |
| `app_update` | `props.prev_version` | On the first launch with a new version. Passive. Sent like `app_install`. |
| `exception` | `name` = exception type (1–200), `props.message` (≤ 256), `props.fatal` (`"1"` or `"0"`), `stack` (string) | Handled and unhandled errors. An exception is passive: it is no action (no effect on bounces). It joins the visit that is open at its time, or starts one: a crash sent with the next launch (time of the crash) makes its launch a crashed visit even when it is the only event, so crash-free visits and visitors count it. (Website and backend errors never start a visit.) A stack over 16 KiB is cut. adnek groups exceptions by a fingerprint: Android (JVM) traces by the first five frames of the app's own code (class, method and file, never line numbers); other traces by SHA-256 of the type and the first five stack frames (lines such as `#0 …`, `at …` or `0 …`; header lines do not count) without numbers and hex addresses. A non-symbolic Dart frame counts by its `virt` offset, so such traces group per build. |

Everything else uses the existing types: `pageview`, `event` (goals as `goal:<id>`), `outlink`, `download`,
`search`, `content_impression`, `content_interaction`, `product_view`, `cart_update`, `order` and `refund`. The user id goes in
the `uid` field (kept only with consent).

**Responses:**

| Status | What the SDK does |
|---|---|
| `202` | Done. Dropped events (bots, exclusions, stale) get `202` too. |
| `400` | The batch is rejected as a whole. The problem body lists every invalid event (below): drop those and resend the rest. |
| `413` | Split the batch. |
| `429` | Wait for `Retry-After` seconds (exposed to browsers for web builds). |
| `5xx`, network error | Keep the queue and back off exponentially (2 s up to 5 min, with jitter). |

The `400` body is problem JSON with the extension member `invalid`, one entry per invalid event (`index` counts from
0 in the request; `detail` starts with `event <index>: ` in a batch). It is missing only when the body as a whole cannot
be read (not JSON, an empty batch or more than 50 events):

```json
{"title": "Invalid payload", "detail": "event 1: name is required for type exception: the exception type (max 200 characters)",
 "invalid": [{"index": 1, "detail": "event 1: name is required for type exception: the exception type (max 200 characters)"},
             {"index": 4, "detail": "event 4: malformed JSON: …"}]}
```

### Retries and duplicates

A request that timed out may still have been stored, so the SDK resends it with the same `eid` values. adnek derives
the stored event id from `eid` (scoped to the app), so:

- **Within 30 seconds** of the first attempt, the queue drops the resent events: they are stored exactly once.
- **Later**, the ingest worker looks the event id up among the app's stored events within one minute of the copy's
  time and drops the copy if the first attempt was stored. This needs the same time on both attempts: send a client
  `ts` (a clock correction with `sent` is rounded to whole minutes for this reason). Without `ts` the copy gets the
  time it arrives, so a retry more than a minute later is stored as a second event.
- A copy that reaches the worker while the first attempt is still being written can be stored twice.
- Without `eid`, only an identical resend of a whole batch within 30 seconds is dropped.

**Rate limits.** The collector limits events per client address (`ADNEK_COLLECTOR_RATE`, `ADNEK_COLLECTOR_BURST`,
[configuration](../configuration.md)). Events of apps that carry a `vid` count per install instead, each with that
limit, and together against 20 times the limit per address, so many devices behind one carrier-grade NAT address are
not throttled.

Example:

```sh
curl -i https://analytics.example.com/api/event \
  -A 'adnek-flutter/0.1.0 (iOS 18.1; iPhone15,2) com.example.shop/2.4.1' \
  -d '[{"site":7,"type":"pageview","url":"app://com.example.shop/checkout","title":"Checkout","vid":"3f9a0c1d2e4b5a69",
        "app":{"version":"2.4.1","build":"412","platform":"ios","os":"iOS","os_version":"18.1",
        "device":"iPhone15,2","device_type":"mobile","sdk":"flutter/0.1.0"}},
       {"site":7,"type":"exception","url":"app://com.example.shop/checkout","vid":"3f9a0c1d2e4b5a69","name":"StateError",
        "props":{"message":"Bad state: no element","fatal":"1"},"stack":"#0 checkout (package:shop/checkout.dart:42:7)"}]'
```
