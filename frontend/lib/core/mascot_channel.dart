import 'package:desktop_multi_window/desktop_multi_window.dart';

import 'l10n.dart';

const mascotWindowArgument = 'memo_mascot';
const mascotLifecycleChannel = WindowMethodChannel('memo/desktop_mascot');

/// The language of the pet's bubbles, from the saved choice or a 'locale' call.
MemoLocale mascotLocale(String? value) => value == 'tr' ? MemoLocale.tr : MemoLocale.en;
