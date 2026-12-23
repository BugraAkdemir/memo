import 'package:flutter/material.dart';

/// How the interface is drawn: shapes, spacing, and the way messages, the
/// chat list and the navigation are laid out. Colours are a separate choice
/// ([MemoPalette]), so any design works with any palette, light or dark.
enum MemoDesign { classic, page, soft, studio, console }

/// A colour family. Every one has a light and a dark set (core/palettes.dart).
enum MemoPalette { bronze, sand, ocean, forest, plum, rose, graphite, midnight }

/// How a conversation is laid out.
enum MessageLayout {
  /// Bubbles with a border: the person on the right, Memo on the left.
  bubbles,

  /// A calm reading column: answers are plain text, no frame around them.
  page,

  /// Messenger style: round bubbles, the person's in the accent colour.
  messenger,

  /// Full-width rows with a name line, separated by hairlines.
  rows,

  /// A prompt mark in front of every message, no frames at all.
  console,
}

/// The fixed measurements of one [MemoDesign].
@immutable
class DesignSpec {
  const DesignSpec({
    required this.signature,
    required this.messages,
    required this.radiusSm,
    required this.radiusMd,
    required this.radiusLg,
    this.radiusButton,
    this.floating = false,
    this.shadows = true,
    this.railWidth = 72,
    this.railLabels = false,
    this.sidebarWidth = 260,
    this.sidebarDetails = true,
    this.topBarBorder = true,
    this.columnMaxWidth,
    this.messageFontSize = 14,
    this.messageLineHeight = 1.7,
    this.monospace = false,
    this.density = VisualDensity.standard,
  });

  /// The palette this design was drawn with; used until the person picks one.
  final MemoPalette signature;
  final MessageLayout messages;

  final double radiusSm;
  final double radiusMd;
  final double radiusLg;

  /// Corner of buttons when it differs from [radiusSm] (pills).
  final double? radiusButton;

  /// Navigation and chat list float as rounded cards over the background.
  /// [MemoDesign.classic] does this in its light mode only — see
  /// [Appearance.floatsIn].
  final bool floating;
  final bool shadows;

  final double railWidth;

  /// Labels under the navigation icons; without them the label is a tooltip.
  final bool railLabels;

  final double sidebarWidth;

  /// Second line (message count, date) under a chat's title.
  final bool sidebarDetails;
  final bool topBarBorder;

  /// Messages and the composer stay inside a centred column of this width.
  final double? columnMaxWidth;

  final double messageFontSize;
  final double messageLineHeight;
  final bool monospace;
  final VisualDensity density;
}

const Map<MemoDesign, DesignSpec> _designs = {
  MemoDesign.classic: DesignSpec(
    signature: MemoPalette.bronze,
    messages: MessageLayout.bubbles,
    radiusSm: 8,
    radiusMd: 14,
    radiusLg: 20,
    railLabels: true,
  ),
  MemoDesign.page: DesignSpec(
    signature: MemoPalette.graphite,
    messages: MessageLayout.page,
    radiusSm: 10,
    radiusMd: 16,
    radiusLg: 24,
    railWidth: 60,
    sidebarWidth: 248,
    sidebarDetails: false,
    topBarBorder: false,
    columnMaxWidth: 760,
    messageFontSize: 15.5,
    messageLineHeight: 1.75,
  ),
  MemoDesign.soft: DesignSpec(
    signature: MemoPalette.plum,
    messages: MessageLayout.messenger,
    radiusSm: 14,
    radiusMd: 20,
    radiusLg: 28,
    radiusButton: 999,
    floating: true,
    railWidth: 72,
    sidebarWidth: 264,
    topBarBorder: false,
    messageFontSize: 14.5,
    messageLineHeight: 1.6,
  ),
  MemoDesign.studio: DesignSpec(
    signature: MemoPalette.ocean,
    messages: MessageLayout.rows,
    radiusSm: 4,
    radiusMd: 6,
    radiusLg: 8,
    shadows: false,
    railWidth: 52,
    sidebarWidth: 232,
    sidebarDetails: false,
    messageFontSize: 13,
    messageLineHeight: 1.6,
    density: VisualDensity(horizontal: -1, vertical: -2),
  ),
  MemoDesign.console: DesignSpec(
    signature: MemoPalette.forest,
    messages: MessageLayout.console,
    radiusSm: 0,
    radiusMd: 2,
    radiusLg: 3,
    shadows: false,
    railWidth: 52,
    sidebarWidth: 240,
    sidebarDetails: false,
    messageFontSize: 13,
    messageLineHeight: 1.65,
    monospace: true,
    density: VisualDensity(horizontal: -1, vertical: -2),
  ),
};

extension MemoDesignSpec on MemoDesign {
  DesignSpec get spec => _designs[this]!;
}

/// Everything the person can choose about how Memo looks, except light/dark
/// (that stays its own setting because it can follow the system).
@immutable
class Appearance {
  const Appearance({
    this.design = MemoDesign.classic,
    this.palette,
    this.textScale = 1.0,
  });

  final MemoDesign design;

  /// Null means "the design's own colours" ([DesignSpec.signature]), so
  /// switching the design shows it the way it was drawn. A colour the person
  /// picked is kept across designs.
  final MemoPalette? palette;

  /// Multiplies the system's own text scale.
  final double textScale;

  static const List<double> textScales = [0.9, 1.0, 1.15, 1.3];

  MemoPalette get effectivePalette => palette ?? design.spec.signature;

  bool floatsIn(Brightness brightness) =>
      design.spec.floating ||
      (design == MemoDesign.classic && brightness == Brightness.light);

  /// Unknown names (written by a newer version) fall back to the default
  /// instead of failing: this is read before the first frame.
  factory Appearance.fromPrefs({String? design, String? palette, double? textScale}) {
    return Appearance(
      design: MemoDesign.values.asNameMap()[design] ?? MemoDesign.classic,
      palette: MemoPalette.values.asNameMap()[palette],
      textScale: textScales.contains(textScale) ? textScale! : 1.0,
    );
  }

  Appearance withDesign(MemoDesign value) =>
      Appearance(design: value, palette: palette, textScale: textScale);

  Appearance withPalette(MemoPalette? value) =>
      Appearance(design: design, palette: value, textScale: textScale);

  Appearance withTextScale(double value) =>
      Appearance(design: design, palette: palette, textScale: value);

  @override
  bool operator ==(Object other) =>
      other is Appearance &&
      other.design == design &&
      other.palette == palette &&
      other.textScale == textScale;

  @override
  int get hashCode => Object.hash(design, palette, textScale);
}
