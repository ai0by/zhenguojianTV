import 'package:duanju_app/danmaku_models.dart';
import 'package:duanju_app/danmaku_overlay.dart';
import 'package:flutter/material.dart';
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

  test('密集段落不再被 4 行上限丢掉大半弹幕', () {
    // 0.8.40 回归：弹幕层原来把行数硬 clamp 到 4 行，热门剧高潮段落
    // （30 秒 120 条）实测只能排下 49 条，丢了近六成 —— 用户看到的就是
    // "弹幕偶尔不出来"。放开到 8 行后能排下 97 条。
    //
    // 这里钉住"别退回 4 行"：同一批数据下 8 行的落地率必须明显高于 4 行。
    final items = [
      for (var i = 0; i < 120; i++)
        DanmakuItem(id: '$i', text: '第$i条弹幕内容', timeMs: i * 250),
    ];
    int planned(int rows) => planDanmaku(
      items,
      width: 390,
      rows: rows,
      measure: (text) => 16.0 * text.runes.length,
    ).length;

    expect(planned(8), greaterThanOrEqualTo(90));
    expect(planned(8), greaterThan(planned(4) + 30));
  });

  test('planDanmaku 同屏上限可调（倍速时降到 24）', () {
    final items = [
      for (var i = 0; i < 120; i++)
        DanmakuItem(id: '$i', text: '弹幕$i', timeMs: i * 100),
    ];
    int planned(int cap) => planDanmaku(
      items,
      width: 390,
      rows: 8,
      maxOnScreen: cap,
      measure: (text) => 16.0 * text.runes.length,
    ).length;
    expect(planned(24), lessThan(planned(40)));
  });

  test('emoji 与文字分段渲染，emoji 略小一号', () {
    // 官方表情是小图，跟文字同高；这边是展开后的 Unicode emoji，混在
    // 白色描边字里基线会跳。切成单独 span 并缩到 0.92 倍。
    const style = TextStyle(fontSize: 16, color: Color(0xFFFFFFFF));
    final spans = danmakuSpans('哈哈哈😂这个[狗头]真的🐶', style);
    expect(spans.length, greaterThan(1));
    expect(spans.any((s) => s.style?.fontSize == 16), isTrue);
    expect(
      spans.any((s) => (s.style?.fontSize ?? 0) < 16),
      isTrue,
      reason: 'emoji 段应该被缩小',
    );
    // 拼回去文字不能丢。
    expect(spans.map((s) => s.text).join(), '哈哈哈😂这个[狗头]真的🐶');
  });
}
