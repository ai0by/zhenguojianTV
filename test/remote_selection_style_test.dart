import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:duanju_app/remote_widgets.dart';

void main() {
  testWidgets('TV 选中态与焦点态是两套完全不同的样式', (tester) async {
    final theme = ThemeData(
      brightness: Brightness.dark,
      colorScheme: const ColorScheme.dark(
        primary: Color(0xFFFF765F),
        onSurface: Colors.white,
      ),
    );
    final idleFocus = FocusNode();
    addTearDown(idleFocus.dispose);

    await tester.pumpWidget(
      MaterialApp(
        theme: theme,
        home: Scaffold(
          body: Column(
            children: [
              RemoteButton(
                key: const ValueKey('selected-item'),
                label: '当前页',
                selected: true,
                onPressed: () {},
              ),
              RemoteButton(
                key: const ValueKey('idle-item'),
                label: '其它页',
                focusNode: idleFocus,
                onPressed: () {},
              ),
            ],
          ),
        ),
      ),
    );

    // 文字层面：选中项加粗 + 主色，未选中项常规字重 + 普通前景色。
    Text textOf(Key key) => tester.widget<Text>(
      find.descendant(of: find.byKey(key), matching: find.byType(Text)),
    );
    expect(textOf(const ValueKey('selected-item')).style?.fontWeight,
        FontWeight.w800);
    expect(textOf(const ValueKey('idle-item')).style?.fontWeight,
        FontWeight.w500);
    expect(textOf(const ValueKey('selected-item')).style?.color,
        theme.colorScheme.primary);
    expect(textOf(const ValueKey('idle-item')).style?.color,
        theme.colorScheme.onSurface);

    // 描边层面：只有"光标停在这里"才画亮色描边；选中态本身不画描边，
    // 改用实心淡底 + 左侧指示条。这样远距离也能分清"当前项"和"待选项"。
    BoxDecoration decorationOf(Key key) => tester.widget<AnimatedContainer>(
      find.descendant(
        of: find.byKey(key),
        matching: find.byType(AnimatedContainer),
      ),
    ).foregroundDecoration as BoxDecoration;

    expect(decorationOf(const ValueKey('selected-item')).border?.top.color,
        Colors.transparent);

    idleFocus.requestFocus();
    await tester.pump();

    expect(decorationOf(const ValueKey('idle-item')).border?.top.color,
        theme.colorScheme.primary);
  });
}
