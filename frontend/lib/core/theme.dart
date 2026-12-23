import 'package:flutter/material.dart';
import 'package:google_fonts/google_fonts.dart';

import 'appearance.dart';

export 'appearance.dart';

part 'palettes.dart';

/// Token bundle for one theme: one palette in one brightness, adjusted to the
/// active design. Carried on [ThemeData] as a [ThemeExtension] and read with
/// `MemoTheme.of(context)`.
class ThemeColors extends ThemeExtension<ThemeColors> {
  final Brightness brightness;
  final Color bgApp; // surface-0 (deepest)
  final Color bgPanel; // surface-1
  final Color bgElement; // surface-2
  final Color bgHover; // surface-3
  final Color textMain; // ink
  final Color textSecondary;
  final Color textMuted; // ink-muted
  final Color textDim; // ink-dim
  final Color textInverse; // text on accent
  final Color borderSoft;
  final Color borderHover;

  // Accent and functional colours. They differ between light and dark (a
  // bronze that reads well on graphite is far too pale on white), which is
  // why they live here; `MemoTheme.accent` & co. return the active ones.
  final Color accent;
  final Color accentLight;
  final Color green;
  final Color red;
  final Color orange;
  final Color brown;

  // Navigation and chat list float as rounded cards instead of sitting flush
  // against the window edge (see Appearance.floatsIn).
  final bool floating;

  // Glass (frosted) extras: translucent panels over a gradient. Only the
  // classic design's light mode uses them.
  final bool isGlass;
  final Gradient? backgroundGradient; // painted behind everything so blur reads
  final double glassBlur; // BackdropFilter sigma for glass surfaces

  const ThemeColors({
    required this.brightness,
    required this.bgApp,
    required this.bgPanel,
    required this.bgElement,
    required this.bgHover,
    required this.textMain,
    required this.textSecondary,
    required this.textMuted,
    required this.textDim,
    required this.textInverse,
    required this.borderSoft,
    required this.borderHover,
    required this.accent,
    required this.accentLight,
    required this.green,
    required this.red,
    required this.orange,
    required this.brown,
    this.floating = false,
    this.isGlass = false,
    this.backgroundGradient,
    this.glassBlur = 0,
  });

  @override
  ThemeColors copyWith({
    Brightness? brightness,
    Color? bgApp,
    Color? bgPanel,
    Color? bgElement,
    Color? bgHover,
    Color? textMain,
    Color? textSecondary,
    Color? textMuted,
    Color? textDim,
    Color? textInverse,
    Color? borderSoft,
    Color? borderHover,
    Color? accent,
    Color? accentLight,
    Color? green,
    Color? red,
    Color? orange,
    Color? brown,
    bool? floating,
    bool? isGlass,
    Gradient? backgroundGradient,
    double? glassBlur,
  }) {
    return ThemeColors(
      brightness: brightness ?? this.brightness,
      bgApp: bgApp ?? this.bgApp,
      bgPanel: bgPanel ?? this.bgPanel,
      bgElement: bgElement ?? this.bgElement,
      bgHover: bgHover ?? this.bgHover,
      textMain: textMain ?? this.textMain,
      textSecondary: textSecondary ?? this.textSecondary,
      textMuted: textMuted ?? this.textMuted,
      textDim: textDim ?? this.textDim,
      textInverse: textInverse ?? this.textInverse,
      borderSoft: borderSoft ?? this.borderSoft,
      borderHover: borderHover ?? this.borderHover,
      accent: accent ?? this.accent,
      accentLight: accentLight ?? this.accentLight,
      green: green ?? this.green,
      red: red ?? this.red,
      orange: orange ?? this.orange,
      brown: brown ?? this.brown,
      floating: floating ?? this.floating,
      isGlass: isGlass ?? this.isGlass,
      backgroundGradient: backgroundGradient ?? this.backgroundGradient,
      glassBlur: glassBlur ?? this.glassBlur,
    );
  }

  @override
  ThemeColors lerp(ThemeColors? other, double t) {
    if (other == null) return this;
    return ThemeColors(
      brightness: t < 0.5 ? brightness : other.brightness,
      bgApp: Color.lerp(bgApp, other.bgApp, t)!,
      bgPanel: Color.lerp(bgPanel, other.bgPanel, t)!,
      bgElement: Color.lerp(bgElement, other.bgElement, t)!,
      bgHover: Color.lerp(bgHover, other.bgHover, t)!,
      textMain: Color.lerp(textMain, other.textMain, t)!,
      textSecondary: Color.lerp(textSecondary, other.textSecondary, t)!,
      textMuted: Color.lerp(textMuted, other.textMuted, t)!,
      textDim: Color.lerp(textDim, other.textDim, t)!,
      textInverse: Color.lerp(textInverse, other.textInverse, t)!,
      borderSoft: Color.lerp(borderSoft, other.borderSoft, t)!,
      borderHover: Color.lerp(borderHover, other.borderHover, t)!,
      accent: Color.lerp(accent, other.accent, t)!,
      accentLight: Color.lerp(accentLight, other.accentLight, t)!,
      green: Color.lerp(green, other.green, t)!,
      red: Color.lerp(red, other.red, t)!,
      orange: Color.lerp(orange, other.orange, t)!,
      brown: Color.lerp(brown, other.brown, t)!,
      floating: t < 0.5 ? floating : other.floating,
      isGlass: t < 0.5 ? isGlass : other.isGlass,
      backgroundGradient: t < 0.5 ? backgroundGradient : other.backgroundGradient,
      glassBlur: glassBlur + (other.glassBlur - glassBlur) * t,
    );
  }
}

/// The active look: a design (shapes and layout), a palette (colours) and a
/// brightness.
///
/// The tokens are static getters on purpose: hundreds of widgets read
/// `MemoTheme.accent` or `MemoTheme.radiusMd` without a BuildContext. MemoApp
/// calls [activate] before it builds the tree and marks every widget for
/// rebuild when something changed (main.dart), so they always agree with [of].
/// They can change at run time, so they are not `const`: an expression that
/// uses one cannot be `const` either.
class MemoTheme {
  MemoTheme._();

  static Appearance _appearance = const Appearance();
  static Brightness _brightness = Brightness.light;
  static ThemeColors _colors = resolve(_appearance, _brightness);
  static final Map<Brightness, ThemeData> _themes = {};
  static int _revision = 0;

  static Appearance get appearance => _appearance;

  /// Measurements of the active design.
  static DesignSpec get design => _appearance.design.spec;

  /// Colours of the active palette in the active brightness.
  static ThemeColors get colors => _colors;

  /// Goes up with every change — a cheap key for caches built from tokens.
  static int get revision => _revision;

  /// Makes [appearance] in [brightness] the active look. Returns whether
  /// anything changed; the caller then has to rebuild the widget tree.
  static bool activate(Appearance appearance, Brightness brightness) {
    if (appearance == _appearance && brightness == _brightness) return false;
    if (appearance != _appearance) _themes.clear();
    _appearance = appearance;
    _brightness = brightness;
    _colors = resolve(appearance, brightness);
    _revision++;
    return true;
  }

  /// The colours [appearance] has in [brightness], without activating it —
  /// previews in Settings and the setup wizard draw themselves with this.
  static ThemeColors resolve(Appearance appearance, Brightness brightness) {
    final set = _palettes[appearance.effectivePalette]!;
    final base = brightness == Brightness.dark ? set.dark : set.light;
    if (appearance.design != MemoDesign.classic || brightness == Brightness.dark) {
      return base.copyWith(floating: appearance.floatsIn(brightness));
    }
    // Classic light: frosted panels over a soft gradient, which gives the
    // blur (GlassSurface) something to diffuse.
    return base.copyWith(
      floating: true,
      isGlass: true,
      bgPanel: base.bgPanel.withValues(alpha: 0.85),
      bgElement: base.bgElement.withValues(alpha: 0.80),
      bgHover: base.bgHover.withValues(alpha: 0.80),
      glassBlur: 24,
      backgroundGradient: LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: [
          base.bgApp,
          Color.alphaBlend(base.accent.withValues(alpha: 0.05), base.bgApp),
          base.bgElement,
        ],
        stops: const [0.0, 0.55, 1.0],
      ),
    );
  }

  /// Colours for the theme around [context].
  static ThemeColors of(BuildContext context) {
    return Theme.of(context).extension<ThemeColors>() ?? _colors;
  }

  /// The active look in one fixed brightness, for places outside a themed
  /// context (setup wizard previews, the Android system bars).
  static ThemeColors get dark => resolve(_appearance, Brightness.dark);
  static ThemeColors get light => resolve(_appearance, Brightness.light);

  // ─── Active tokens ────────────────────────────────────────────

  static Color get accent => _colors.accent;
  static Color get accentLight => _colors.accentLight;
  static Color get accentHover => _colors.accentLight;

  /// Accent tints: selected rows and soft fills, and the slightly stronger
  /// one behind an accent-coloured mark.
  static Color get accentMuted => _colors.accent.withValues(alpha: 0.14);
  static Color get accentPale => _colors.accent.withValues(alpha: 0.20);

  static Color get green => _colors.green;
  static Color get successGreen => _colors.green;
  static Color get red => _colors.red;
  static Color get warningOrange => _colors.orange;
  static Color get warmBrown => _colors.brown;

  static double get radiusSm => design.radiusSm;
  static double get radiusMd => design.radiusMd;
  static double get radiusLg => design.radiusLg;
  static double get radiusButton => design.radiusButton ?? design.radiusSm;

  /// Bundled monospace font: code, file names, technical values — and the
  /// whole interface in the console design.
  static const String monoFont = 'JetBrains Mono';

  // Below this width, screens with a fixed-width sidebar (ChatSidebar,
  // _AgentSidebar) move it into a Drawer instead of showing it inline, and
  // AppShell hides its own NavRail in favor of a hamburger-triggered
  // drawer — see app_shell.dart/chat_screen.dart/agent_screen.dart.
  static const double mobileNavBreakpoint = 600;

  /// Room for the phone's menu button, which AppShell lays over the corner of
  /// every page: what a page leaves free at the start of its first row. Nothing
  /// where the navigation rail is shown.
  static double menuInset(BuildContext context) =>
      MediaQuery.sizeOf(context).width < mobileNavBreakpoint ? 44 : 0;

  /// Height of the bar on top of a chat. The flat designs are the dense ones: a
  /// lower bar leaves more room to read.
  static double get topBarHeight => design.shadows ? 56 : 44;

  // ─── Shadows ──────────────────────────────────────────────────
  // Black on dark surfaces; a much lighter tint of the text colour on light
  // ones, where black at the same strength looks dirty. None in flat designs.
  static List<BoxShadow> _shadow(double blur, double dy, double onDark, double onLight) {
    if (!design.shadows) return const [];
    final dark = _brightness == Brightness.dark;
    return [
      BoxShadow(
        color: (dark ? Colors.black : _colors.textMain)
            .withValues(alpha: dark ? onDark : onLight),
        blurRadius: blur,
        offset: Offset(0, dy),
      ),
    ];
  }

  static List<BoxShadow> get shadowSm => _shadow(8, 2, 0.20, 0.06);
  static List<BoxShadow> get shadowMd => _shadow(16, 4, 0.25, 0.08);
  static List<BoxShadow> get shadowLg => _shadow(32, 8, 0.30, 0.10);

  // ─── Typography ───────────────────────────────────────────────
  // Schibsted Grotesk for display/headline/title (characterful, premium,
  // strong numerals for the download %); Inter for body/label legibility.
  static TextTheme _buildTextTheme(ThemeColors c, DesignSpec design) {
    // Fonts are bundled in assets/fonts/ so desktop and offline launches never
    // stall on or require HTTP fetches to fonts.gstatic.com.
    GoogleFonts.config.allowRuntimeFetching = false;
    final base = ThemeData(brightness: c.brightness).textTheme;
    if (design.monospace) {
      return base.apply(
        fontFamily: monoFont,
        bodyColor: c.textMain,
        displayColor: c.textMain,
      );
    }
    final body = GoogleFonts.interTextTheme(base);
    final display = GoogleFonts.schibstedGroteskTextTheme(base);

    return body
        .copyWith(
          displayLarge: display.displayLarge?.copyWith(fontWeight: FontWeight.w600),
          displayMedium: display.displayMedium?.copyWith(fontWeight: FontWeight.w600),
          displaySmall: display.displaySmall?.copyWith(fontWeight: FontWeight.w600),
          headlineLarge: display.headlineLarge?.copyWith(fontWeight: FontWeight.w600),
          headlineMedium: display.headlineMedium?.copyWith(fontWeight: FontWeight.w600),
          headlineSmall: display.headlineSmall?.copyWith(fontWeight: FontWeight.w600),
          titleLarge: display.titleLarge?.copyWith(fontWeight: FontWeight.w600),
        )
        .apply(bodyColor: c.textMain, displayColor: c.textMain);
  }

  // ─── ThemeData builder ────────────────────────────────────────
  static ThemeData _build(ThemeColors c, DesignSpec design) {
    final textTheme = _buildTextTheme(c, design);
    final button = RoundedRectangleBorder(
      borderRadius: BorderRadius.circular(design.radiusButton ?? design.radiusSm),
    );
    final small = RoundedRectangleBorder(
      borderRadius: BorderRadius.circular(design.radiusSm),
    );

    final scheme = c.brightness == Brightness.light
        ? ColorScheme.light(
            surface: c.bgApp,
            onSurface: c.textMain,
            primary: c.accent,
            onPrimary: c.textInverse,
            secondary: c.accentLight,
            onSecondary: c.textInverse,
            tertiary: c.brown,
            error: c.red,
            outline: c.borderSoft,
            surfaceContainerHighest: c.bgPanel,
          )
        : ColorScheme.dark(
            surface: c.bgApp,
            onSurface: c.textMain,
            primary: c.accent,
            onPrimary: c.textInverse,
            secondary: c.accentLight,
            onSecondary: c.textInverse,
            tertiary: c.brown,
            error: c.red,
            outline: c.borderSoft,
            surfaceContainerHighest: c.bgPanel,
          );

    return ThemeData(
      useMaterial3: true,
      brightness: c.brightness,
      fontFamily: design.monospace ? monoFont : null,
      visualDensity: design.density,
      scaffoldBackgroundColor: c.bgApp,
      extensions: [c],
      colorScheme: scheme,
      textTheme: textTheme,
      appBarTheme: AppBarTheme(
        backgroundColor: c.bgApp,
        foregroundColor: c.textMain,
        elevation: 0,
        scrolledUnderElevation: 0,
        titleTextStyle: textTheme.titleLarge?.copyWith(
          fontWeight: FontWeight.w600,
          color: c.textMain,
        ),
      ),
      cardTheme: CardThemeData(
        color: c.bgPanel,
        elevation: 0,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(design.radiusMd),
          side: BorderSide(color: c.borderSoft),
        ),
      ),
      inputDecorationTheme: InputDecorationTheme(
        filled: true,
        fillColor: c.bgElement,
        contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        border: OutlineInputBorder(
          borderRadius: BorderRadius.circular(design.radiusMd),
          borderSide: BorderSide(color: c.borderSoft),
        ),
        enabledBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(design.radiusMd),
          borderSide: BorderSide(color: c.borderSoft),
        ),
        focusedBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(design.radiusMd),
          borderSide: BorderSide(color: c.accent, width: 1.5),
        ),
        hintStyle: textTheme.bodyMedium?.copyWith(color: c.textDim),
      ),
      elevatedButtonTheme: ElevatedButtonThemeData(
        style: ElevatedButton.styleFrom(
          backgroundColor: c.accent,
          foregroundColor: c.textInverse,
          elevation: 0,
          padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 14),
          shape: button,
          textStyle: textTheme.labelLarge?.copyWith(fontWeight: FontWeight.w600),
        ),
      ),
      outlinedButtonTheme: OutlinedButtonThemeData(
        style: OutlinedButton.styleFrom(
          foregroundColor: c.textMain,
          side: BorderSide(color: c.borderHover),
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 12),
          shape: button,
        ),
      ),
      filledButtonTheme: FilledButtonThemeData(
        style: FilledButton.styleFrom(shape: button),
      ),
      segmentedButtonTheme: SegmentedButtonThemeData(
        style: SegmentedButton.styleFrom(shape: button),
      ),
      chipTheme: ChipThemeData(shape: small),
      popupMenuTheme: PopupMenuThemeData(shape: small),
      textButtonTheme: TextButtonThemeData(
        style: TextButton.styleFrom(
          shape: button,
          foregroundColor: c.accent,
          textStyle: textTheme.labelLarge?.copyWith(fontWeight: FontWeight.w500),
        ),
      ),
      iconButtonTheme: IconButtonThemeData(
        style: IconButton.styleFrom(
          foregroundColor: c.textMuted,
        ),
      ),
      dividerTheme: DividerThemeData(
        color: c.borderSoft,
        thickness: 1,
        space: 0,
      ),
      dialogTheme: DialogThemeData(
        // Dialogs stay opaque: glass panels are translucent.
        backgroundColor: c.bgPanel.withValues(alpha: 1),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(design.radiusLg),
        ),
        titleTextStyle: textTheme.titleLarge?.copyWith(
          fontWeight: FontWeight.w600,
          color: c.textMain,
        ),
      ),
      tooltipTheme: TooltipThemeData(
        decoration: BoxDecoration(
          color: c.bgHover,
          borderRadius: BorderRadius.circular(design.radiusSm),
          border: Border.all(color: c.borderSoft),
        ),
        textStyle: textTheme.bodySmall?.copyWith(color: c.textMain),
      ),
      scrollbarTheme: ScrollbarThemeData(
        thumbColor: WidgetStateProperty.all(c.bgHover),
        thickness: WidgetStateProperty.all(4),
        radius: const Radius.circular(999),
      ),
      snackBarTheme: SnackBarThemeData(
        backgroundColor: c.bgHover,
        contentTextStyle: textTheme.bodyMedium?.copyWith(color: c.textMain),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(design.radiusSm),
        ),
        behavior: SnackBarBehavior.floating,
      ),
    );
  }

  static ThemeData _themeFor(Brightness brightness) => _themes.putIfAbsent(
      brightness, () => _build(resolve(_appearance, brightness), design));

  /// ThemeData of the active look. Cached until the look changes: MaterialApp
  /// animates every time it is handed a different object.
  static ThemeData get themeData => _themeFor(Brightness.light);
  static ThemeData get darkThemeData => _themeFor(Brightness.dark);
}
