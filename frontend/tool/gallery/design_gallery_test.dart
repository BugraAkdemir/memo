// Renders the real app shell in every design into PNG files, so a change to the
// look can be judged by eye without a device:
//
//   flutter test tool/gallery --update-goldens
//
// The pictures land in tool/gallery/goldens (git-ignored). The "UI Gallery"
// workflow does the same and keeps them as a build artifact. This is not a
// comparison test: it lives outside test/ and is never part of the normal run.
// ignore_for_file: invalid_use_of_visible_for_testing_member
import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show debugDisableShadows;
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/calendar_notice_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/learning_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/screens/app_shell.dart';
import 'package:memo_flutter/widgets/settings_dialog.dart';

const _chats = [
  ('c1', 'İstanbul gezi planı', 6),
  ('c2', 'Vergi evraklarını özetle', 12),
  ('c3', 'Python betiği', 4),
  ('c4', 'Haftalık yemek listesi', 9),
  ('c5', 'Ev kirası sözleşmesi', 3),
];

const _messages = [
  ChatMessage(
    role: 'user',
    content: 'Hafta sonu için İstanbul planı yapar mısın?',
    timestamp: '14:02',
  ),
  ChatMessage(
    role: 'assistant',
    timestamp: '14:02',
    memoryUsed: 2,
    durationSecs: 3.1,
    content: '''
Cuma akşamı geleceğini söylemiştin, planı ona göre kaydırdım:

### Cumartesi
- **09.00** Topkapı Sarayı, bilet önceden
- **13.00** Karaköy'de öğle yemeği

```python
for gun in plan:
    print(gun.saat, gun.yer)
```

Takvimine de ekleyeyim mi?''',
  ),
  ChatMessage(
    role: 'user',
    content: 'Evet, ekle. Pazar da boş kalsın.',
    timestamp: '14:03',
  ),
];

/// Answers every request with something harmless; long-lived streams stay open.
class _Backend implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    const streams = [
      '/api/calendar/changes',
      '/api/tasks/events',
      '/api/agent/events',
      '/api/proactive/stream',
    ];
    if (streams.contains(options.path)) {
      final c = StreamController<Uint8List>();
      cancelFuture?.then((_) {
        if (!c.isClosed) c.close();
      });
      return ResponseBody(c.stream, 200, headers: {
        Headers.contentTypeHeader: ['text/event-stream'],
      });
    }
    const lists = [
      '/api/models',
      '/api/providers',
      '/api/skills',
      '/api/tasklists',
      '/api/tasks/running',
      '/api/mail/accounts',
      '/api/routines',
      '/api/learning/patterns',
      '/api/memory/files',
      '/api/calendar/events',
    ];
    final Object data = switch (options.path) {
      '/api/chats' => [
          for (final (id, title, count) in _chats)
            {
              'id': id,
              'title': title,
              'created_at': '2026-12-20 10:00',
              'updated_at': '2026-12-23 14:03',
              'msg_count': count,
            },
        ],
      // Every start opens a fresh chat; here that is the one with the messages.
      '/api/chats/new' => {'id': 'c1'},
      '/api/version' => {'current': '5.3.0'},
      '/api/remote-access' => {'enabled': false, 'beta': false},
      '/api/onboarding/status' => {'complete': true},
      final path when lists.contains(path) => const <dynamic>[],
      _ => const <String, dynamic>{},
    };
    return ResponseBody.fromString(jsonEncode(data), 200, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}

class _ActiveChat extends ActiveChatIdNotifier {
  @override
  Future<String> build() async => 'c1';
}

class _Messages extends MessagesNotifier {
  @override
  Future<List<ChatMessage>> build() async => _messages;
}

Future<void> _loadFonts() async {
  GoogleFonts.config.allowRuntimeFetching = false;
  for (final weight in [FontWeight.w400, FontWeight.w500, FontWeight.w600, FontWeight.w700]) {
    GoogleFonts.inter(fontWeight: weight);
    GoogleFonts.schibstedGrotesk(fontWeight: weight);
  }
  await GoogleFonts.pendingFonts();
  // Icons and JetBrains Mono: tests do not load declared fonts by themselves.
  final manifest = json.decode(await rootBundle.loadString('FontManifest.json')) as List;
  for (final family in manifest.cast<Map<String, dynamic>>()) {
    final loader = FontLoader(family['family'] as String);
    for (final font in (family['fonts'] as List).cast<Map<String, dynamic>>()) {
      loader.addFont(rootBundle.load(font['asset'] as String));
    }
    await loader.load();
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUpAll(_loadFonts);

  Future<void> render(
    WidgetTester tester, {
    required String name,
    required Appearance appearance,
    required Brightness brightness,
    Size size = const Size(1280, 800),
    bool settings = false,
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    L10n.setLocale(MemoLocale.tr);
    SharedPreferences.setMockInitialValues({
      'memo_setup_complete': true,
      'memo_launchpad_seen': true,
      'memo_tour_seen': true,
      'memo_locale': 'tr',
      'memo_design': appearance.design.name,
      if (appearance.palette != null) 'memo_palette': appearance.palette!.name,
      'memo_theme_mode': brightness.name,
      // A phone without a saved address shows the "connect" screen instead.
      'memo_api_base_url': 'http://memo.test',
    });
    final prefs = await SharedPreferences.getInstance();
    final api = MemoApiClient(baseUrl: 'http://memo.test');
    api.dio.httpClientAdapter = _Backend();
    final container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(api),
      prefsProvider.overrideWithValue(prefs),
      authGateProvider.overrideWith(
        (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
      ),
      setupCompleteProvider.overrideWith(
        (ref) => SetupCompleteNotifier(ref, prefs, confirmWithBackend: false),
      ),
      onboardingCheckedProvider.overrideWith((ref) => true),
      connectionStatusProvider.overrideWith((ref) => Stream.value(true)),
      llamaInstalledProvider.overrideWith((ref) async => true),
      pendingProactiveSuggestionProvider.overrideWith((ref) => const Stream.empty()),
      calendarNoticesProvider.overrideWith((ref) => const Stream.empty()),
      activeChatIdProvider.overrideWith(_ActiveChat.new),
      messagesProvider.overrideWith(_Messages.new),
    ]);

    // The voice recorder looks for its plugin at start.
    const recorder = MethodChannel('com.llfbandit.record/messages');
    tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(recorder, (_) async => null);
    // Tests draw shadows as solid blocks unless told otherwise.
    debugDisableShadows = false;

    MemoTheme.activate(appearance, brightness);
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: MaterialApp(
          debugShowCheckedModeBanner: false,
          theme: brightness == Brightness.light
              ? MemoTheme.themeData
              : MemoTheme.darkThemeData,
          home: const AppShell(),
        ),
      ),
    );
    // Pictures decode outside the fake clock.
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 400)));
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 200));
    }
    if (settings) {
      unawaited(showDialog<void>(
        context: tester.element(find.byType(AppShell)),
        builder: (_) => const SettingsDialog(
          initialTab: SettingsDialog.appearanceTabIndex,
        ),
      ));
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 200));
      }
    }
    // Report layout errors by name instead of failing on the first one: the
    // picture shows them.
    final error = tester.takeException();
    if (error != null) debugPrint('GALLERY $name: $error');
    await expectLater(
      find.byType(MaterialApp),
      matchesGoldenFile('goldens/$name.png'),
    );

    debugDisableShadows = true;
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump(const Duration(milliseconds: 500));
    container.dispose();
    api.dio.close(force: true);
  }

  // The brightness each design was drawn in first, then the other one.
  const drawn = {
    MemoDesign.classic: Brightness.dark,
    MemoDesign.page: Brightness.light,
    MemoDesign.soft: Brightness.light,
    MemoDesign.studio: Brightness.dark,
    MemoDesign.console: Brightness.dark,
  };
  for (final design in MemoDesign.values) {
    final appearance = Appearance(design: design);
    for (final brightness in Brightness.values) {
      testWidgets('${design.name} ${brightness.name}', (tester) async {
        await render(
          tester,
          name: '${design.name}_${brightness.name}',
          appearance: appearance,
          brightness: brightness,
        );
      }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
    }
    testWidgets('${design.name} phone', (tester) async {
      await render(
        tester,
        name: '${design.name}_phone',
        appearance: appearance,
        brightness: drawn[design]!,
        size: const Size(390, 844),
      );
    }, variant: TargetPlatformVariant.only(TargetPlatform.android));
  }
  testWidgets('settings', (tester) async {
    await render(
      tester,
      name: 'settings_appearance',
      appearance: const Appearance(),
      brightness: Brightness.dark,
      settings: true,
    );
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
}
