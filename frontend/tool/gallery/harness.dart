// The real app shell in front of a backend that answers from a map, drawn into a
// PNG. Used by design_gallery_test.dart and readme_shots_test.dart.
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

/// Answers every request with [data] or something harmless; long-lived streams
/// stay open.
class GalleryBackend implements HttpClientAdapter {
  GalleryBackend(this.data);

  /// What single paths answer; the rest gets an empty answer.
  final Map<String, Object> data;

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
    if (options.path.startsWith('https://')) {
      return ResponseBody.fromString('', 404); // nothing is asked from the internet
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
    final given = data[options.path];
    final Object answer = given ?? switch (options.path) {
      // Every start opens a fresh chat; here that is the one with the messages.
      '/api/chats/new' => {'id': 'c1'},
      '/api/version' => {'current': '5.3.0'},
      '/api/remote-access' => {'enabled': false, 'beta': false},
      '/api/onboarding/status' => {'complete': true},
      final path when lists.contains(path) => const <dynamic>[],
      _ => const <String, dynamic>{},
    };
    return ResponseBody.fromString(jsonEncode(answer), 200, headers: {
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
  _Messages(this.messages);
  final List<ChatMessage> messages;
  @override
  Future<List<ChatMessage>> build() async => messages;
}

Future<void> loadGalleryFonts() async {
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

/// Draws the shell into goldens/[name].png. [act] runs once it stands: opens a page,
/// a dialog, a question.
Future<void> renderShell(
  WidgetTester tester, {
  required String name,
  required Appearance appearance,
  required Brightness brightness,
  required Map<String, Object> data,
  required List<ChatMessage> messages,
  MemoLocale locale = MemoLocale.tr,
  Size size = const Size(1280, 800),
  Future<void> Function(ProviderContainer container)? act,
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  L10n.setLocale(locale);
  SharedPreferences.setMockInitialValues({
    'memo_setup_complete': true,
    'memo_launchpad_seen': true,
    'memo_tour_seen': true,
    'memo_locale': locale.name,
    'memo_design': appearance.design.name,
    if (appearance.palette != null) 'memo_palette': appearance.palette!.name,
    'memo_theme_mode': brightness.name,
    // A phone without a saved address shows the "connect" screen instead.
    'memo_api_base_url': 'http://memo.test',
  });
  final prefs = await SharedPreferences.getInstance();
  final api = MemoApiClient(baseUrl: 'http://memo.test');
  api.dio.httpClientAdapter = GalleryBackend(data);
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
    messagesProvider.overrideWith(() => _Messages(messages)),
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
  if (act != null) {
    await act(container);
    for (var i = 0; i < 6; i++) {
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

