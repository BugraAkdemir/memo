import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/l10n.dart';
import '../../../core/theme.dart';
import '../../../providers/settings_provider.dart';
import '../design_preview.dart';

/// Settings › Appearance: the design (shapes and layout), its colours, light
/// or dark, and the text size. Everything applies at once and only on this
/// device; the drawings are painted with the real tokens, so they always show
/// what a choice looks like.
class AppearanceTab extends ConsumerWidget {
  const AppearanceTab({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final appearance = ref.watch(appearanceProvider);
    final notifier = ref.read(appearanceProvider.notifier);
    final brightness = Theme.of(context).brightness;

    return ListView(
      padding: const EdgeInsets.fromLTRB(32, 28, 32, 32),
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                L10n.t('tab_appearance'),
                style: Theme.of(context).textTheme.titleLarge?.copyWith(
                      fontWeight: FontWeight.bold,
                      color: c.textMain,
                    ),
              ),
            ),
            if (appearance != const Appearance())
              TextButton(
                key: const Key('appearance_reset'),
                onPressed: notifier.reset,
                child: Text(L10n.t('appearance_reset')),
              ),
          ],
        ),
        const SizedBox(height: 20),
        _Heading(L10n.t('appearance_design'), hint: L10n.t('appearance_design_hint')),
        LayoutBuilder(
          builder: (context, constraints) {
            // As many equal columns as fit, at least 190 px each.
            const gap = 14.0;
            final columns =
                ((constraints.maxWidth + gap) / (190 + gap)).floor().clamp(1, 3);
            final width =
                (constraints.maxWidth - gap * (columns - 1)) / columns;
            return Wrap(
              spacing: gap,
              runSpacing: gap,
              children: [
                for (final design in MemoDesign.values)
                  SizedBox(
                    width: width,
                    child: _DesignCard(
                      design: design,
                      // In its own colours unless the person fixed one.
                      preview: Appearance(design: design, palette: appearance.palette),
                      brightness: brightness,
                      selected: appearance.design == design,
                      onTap: () => notifier.setDesign(design),
                    ),
                  ),
              ],
            );
          },
        ),
        const SizedBox(height: 30),
        _Heading(L10n.t('appearance_palette')),
        Wrap(
          spacing: 10,
          runSpacing: 10,
          children: [
            _PaletteChip(
              key: const Key('palette_auto'),
              label: L10n.t('palette_auto'),
              colors: MemoTheme.resolve(
                Appearance(design: appearance.design),
                brightness,
              ),
              selected: appearance.palette == null,
              onTap: () => notifier.setPalette(null),
            ),
            for (final palette in MemoPalette.values)
              _PaletteChip(
                key: Key('palette_${palette.name}'),
                label: L10n.t('palette_${palette.name}'),
                colors: MemoTheme.resolve(
                  Appearance(design: appearance.design, palette: palette),
                  brightness,
                ),
                selected: appearance.palette == palette,
                onTap: () => notifier.setPalette(palette),
              ),
          ],
        ),
        const SizedBox(height: 30),
        _Heading(L10n.t('appearance_brightness')),
        _Choice<String>(
          value: ref.watch(themeModeProvider),
          options: {
            'light': L10n.t('theme_light'),
            'dark': L10n.t('theme_dark'),
            'system': L10n.t('theme_system'),
          },
          onChanged: ref.read(themeModeProvider.notifier).setMode,
        ),
        const SizedBox(height: 30),
        _Heading(L10n.t('appearance_text_size')),
        _Choice<double>(
          value: appearance.textScale,
          options: {
            Appearance.textScales[0]: L10n.t('text_size_small'),
            Appearance.textScales[1]: L10n.t('text_size_normal'),
            Appearance.textScales[2]: L10n.t('text_size_large'),
            Appearance.textScales[3]: L10n.t('text_size_xlarge'),
          },
          onChanged: notifier.setTextScale,
        ),
      ],
    );
  }
}

class _Heading extends StatelessWidget {
  const _Heading(this.title, {this.hint});

  final String title;
  final String? hint;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            title,
            style: TextStyle(
              fontSize: 14,
              fontWeight: FontWeight.w600,
              color: c.textMain,
            ),
          ),
          if (hint != null) ...[
            const SizedBox(height: 4),
            Text(hint!, style: TextStyle(fontSize: 12, color: c.textDim)),
          ],
        ],
      ),
    );
  }
}

class _DesignCard extends StatelessWidget {
  const _DesignCard({
    required this.design,
    required this.preview,
    required this.brightness,
    required this.selected,
    required this.onTap,
  });

  final MemoDesign design;
  final Appearance preview;
  final Brightness brightness;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final radius = BorderRadius.circular(MemoTheme.radiusMd);
    return Semantics(
      button: true,
      selected: selected,
      child: Material(
        color: c.bgPanel,
        borderRadius: radius,
        child: InkWell(
          key: Key('design_${design.name}'),
          borderRadius: radius,
          onTap: onTap,
          child: Container(
            padding: const EdgeInsets.all(8),
            decoration: BoxDecoration(
              borderRadius: radius,
              border: Border.all(
                // Same width in both states, so selecting does not shift it.
                width: 2,
                color: selected ? MemoTheme.accent : c.borderSoft,
              ),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  child: DesignPreview(appearance: preview, brightness: brightness),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(4, 10, 4, 4),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        children: [
                          Expanded(
                            child: Text(
                              L10n.t('design_${design.name}'),
                              style: TextStyle(
                                fontSize: 13,
                                fontWeight: FontWeight.w600,
                                color: c.textMain,
                              ),
                            ),
                          ),
                          if (selected)
                            Icon(Icons.check_circle, size: 16, color: MemoTheme.accent),
                        ],
                      ),
                      const SizedBox(height: 2),
                      Text(
                        L10n.t('design_${design.name}_desc'),
                        style: TextStyle(fontSize: 11.5, height: 1.35, color: c.textMuted),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _PaletteChip extends StatelessWidget {
  const _PaletteChip({
    super.key,
    required this.label,
    required this.colors,
    required this.selected,
    required this.onTap,
  });

  final String label;
  final ThemeColors colors;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final radius = BorderRadius.circular(MemoTheme.radiusMd);
    return Semantics(
      button: true,
      selected: selected,
      child: Material(
        color: c.bgPanel,
        borderRadius: radius,
        child: InkWell(
          borderRadius: radius,
          onTap: onTap,
          child: Container(
            padding: const EdgeInsets.fromLTRB(8, 8, 14, 8),
            decoration: BoxDecoration(
              borderRadius: radius,
              border: Border.all(
                width: 2,
                color: selected ? MemoTheme.accent : c.borderSoft,
              ),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Container(
                  width: 30,
                  height: 24,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(
                    color: colors.bgApp,
                    borderRadius: BorderRadius.circular(6),
                    border: Border.all(color: c.borderHover),
                  ),
                  child: Container(
                    width: 12,
                    height: 12,
                    decoration: BoxDecoration(
                      color: colors.accent,
                      shape: BoxShape.circle,
                    ),
                  ),
                ),
                const SizedBox(width: 10),
                Text(
                  label,
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: selected ? FontWeight.w600 : FontWeight.w400,
                    color: c.textMain,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A row of labelled options that wraps on narrow screens (a SegmentedButton
/// overflows there, and Turkish labels are longer than English ones).
class _Choice<T> extends StatelessWidget {
  const _Choice({
    required this.value,
    required this.options,
    required this.onChanged,
  });

  final T value;
  final Map<T, String> options;
  final ValueChanged<T> onChanged;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (final MapEntry(:key, value: label) in options.entries)
          ChoiceChip(
            key: Key('choice_$key'),
            label: Text(label),
            selected: key == value,
            showCheckmark: false,
            backgroundColor: c.bgPanel,
            selectedColor: MemoTheme.accentMuted,
            side: BorderSide(
              width: 1.5,
              color: key == value ? MemoTheme.accent : c.borderSoft,
            ),
            labelStyle: TextStyle(
              fontSize: 13,
              fontWeight: key == value ? FontWeight.w600 : FontWeight.w400,
              color: c.textMain,
            ),
            onSelected: (_) => onChanged(key),
          ),
      ],
    );
  }
}
