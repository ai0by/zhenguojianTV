import 'package:duanju_app/danmaku_controller.dart';
import 'package:duanju_app/danmaku_models.dart';
import 'package:duanju_app/danmaku_overlay.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'fixtures.dart';

class _OverlayRepository extends FixtureRepository {
  @override
  Future<DanmakuPage> danmaku(
    PlaybackPlan plan, {
    required int startMs,
    required int durationMs,
  }) async => DanmakuPage(
    episodeId: plan.danmakuId,
    startMs: startMs,
    nextMs: durationMs < startMs + danmakuWindowMs
        ? durationMs
        : startMs + danmakuWindowMs,
    items: [
      DanmakuItem(id: 'a', text: '第一条弹幕😂', timeMs: startMs + 500),
      DanmakuItem(id: 'b', text: '第二条弹幕', timeMs: startMs + 1500),
    ],
  );
}

void main() {
  testWidgets('弹幕层用单个 CustomPaint 渲染且能跟随自算时间轴推进（0.8.47）', (tester) async {
    await tester.binding.setSurfaceSize(const Size(390, 844));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final controller = DanmakuController(_OverlayRepository())
      ..setPlan(
        const PlaybackPlan(
          url: 'http://127.0.0.1/danmaku',
          session: 'session-1',
          danmakuId: '7001',
        ),
      );
    addTearDown(controller.dispose);
    controller.update(
      position: Duration.zero,
      duration: const Duration(minutes: 5),
      speed: 1,
      playing: true,
      buffering: false,
      foreground: true,
      available: true,
    );
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: DanmakuOverlay(controller: controller, aspectRatio: 9 / 16),
        ),
      ),
    );
    await tester.pump();
    expect(controller.items, hasLength(2));
    expect(find.byKey(const ValueKey('danmaku-canvas')), findsOneWidget);
    // 没有任何按条创建的 widget（旧的每条一个 AnimationController 方案）。
    expect(find.byType(Positioned), findsNothing);
    // 推进到弹幕出场时间，ticker 驱动重绘不抛异常。
    controller.update(
      position: const Duration(milliseconds: 800),
      duration: const Duration(minutes: 5),
      speed: 1,
      playing: true,
      buffering: false,
      foreground: true,
      available: true,
    );
    await tester.pump(const Duration(milliseconds: 16));
    await tester.pump(const Duration(milliseconds: 16));
    expect(tester.takeException(), isNull);
    // 先卸载弹幕层，再结束测试（避免活跃 Ticker 被测试框架判为泄漏）。
    await tester.pumpWidget(const SizedBox());
  });
}
