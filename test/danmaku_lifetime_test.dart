import 'package:duanju_app/danmaku_models.dart';
import 'package:duanju_app/danmaku_overlay.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('手机 / Windows 弹幕仍走固定 8 秒', () {
    for (final textWidth in [40.0, 400.0, 2400.0]) {
      expect(
        danmakuTravelLifetimeMs(
          screenWidth: 390,
          textWidth: textWidth,
        ),
        danmakuLifetimeMs,
      );
    }
  });

  test('电视弹幕按像素速度：长短弹幕视觉速度一致', () {
    const screenWidth = 1920.0;
    final short = danmakuTravelLifetimeMs(
      screenWidth: screenWidth,
      textWidth: 120,
      pixelsPerSecond: danmakuTvPixelsPerSecond,
    );
    final long = danmakuTravelLifetimeMs(
      screenWidth: screenWidth,
      textWidth: 1200,
      pixelsPerSecond: danmakuTvPixelsPerSecond,
    );

    // 长弹幕走得更远，所以需要更长的存活时间，而不是更快闪过。
    expect(long, greaterThan(short));

    final shortSpeed = (screenWidth + 120) / short * 1000;
    final longSpeed = (screenWidth + 1200) / long * 1000;
    expect(
      (shortSpeed - longSpeed).abs(),
      lessThan(1),
      reason: '长短弹幕速度应基本一致，实测 $shortSpeed vs $longSpeed px/s',
    );
  });

  test('电视弹幕时长受上下限保护', () {
    final min = danmakuTravelLifetimeMs(
      screenWidth: 600,
      textWidth: 10,
      pixelsPerSecond: danmakuTvPixelsPerSecond,
    );
    final max = danmakuTravelLifetimeMs(
      screenWidth: 1920,
      textWidth: 3200,
      pixelsPerSecond: danmakuTvPixelsPerSecond,
    );
    expect(min, danmakuTvLifetimeMinMs);
    expect(max, danmakuTvLifetimeMaxMs);
  });

  test('planDanmaku 给电视每条弹幕单独算时长', () {
    final items = [
      const DanmakuItem(id: 'short', text: '好看', timeMs: 0),
      const DanmakuItem(id: 'long', text: '这一条弹幕特别特别长', timeMs: 8000),
    ];
    final flights = planDanmaku(
      items,
      width: 1920,
      rows: 4,
      // 按字数放大文字宽度，模拟真实测量。
      measure: (text) => 60.0 * text.runes.length,
      pixelsPerSecond: danmakuTvPixelsPerSecond,
    );

    expect(flights, hasLength(2));
    final short = flights.firstWhere((flight) => flight.item.id == 'short');
    final long = flights.firstWhere((flight) => flight.item.id == 'long');
    expect(long.width, greaterThan(short.width));
    expect(long.lifetimeMs, greaterThan(short.lifetimeMs));
    expect(flights.every((f) => f.lane >= 0 && f.lane < 4), isTrue);
  });

  test('planDanmaku 手机档所有弹幕共用 8 秒', () {
    final items = [
      const DanmakuItem(id: '1', text: '短', timeMs: 0),
      const DanmakuItem(id: '2', text: '这是一条比较长的弹幕内容', timeMs: 1000),
    ];
    final flights = planDanmaku(
      items,
      width: 390,
      rows: 2,
      measure: (text) => 20.0 * text.runes.length,
    );
    expect(flights, isNotEmpty);
    expect(flights.every((f) => f.lifetimeMs == danmakuLifetimeMs), isTrue);
  });
}
