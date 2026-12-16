import 'package:flutter_test/flutter_test.dart';

import 'package:duanju_app/danmaku_controller.dart';
import 'package:duanju_app/danmaku_models.dart';
import 'package:duanju_app/models.dart';

import 'fixtures.dart';

/// 可控时钟：`testWidgets` 的假时钟只管 Timer，`DateTime.now` 还是真实时间，
/// 而退避判定用的是后者 —— 不注入时钟，"定时器到点了但退避还没到"会成为假失败。
class _Clock {
  DateTime value = DateTime(2026, 1, 1);
  DateTime call() => value;
  void advance(Duration delta) => value = value.add(delta);
}

/// 只覆盖弹幕接口的假仓库（其余沿用 FixtureRepository）。
class _DanmakuRepository extends FixtureRepository {
  _DanmakuRepository({this.failuresBeforeSuccess = 0});

  /// 前 N 次请求失败，用来验证"失败之后自己会重试"。
  final int failuresBeforeSuccess;
  int calls = 0;

  @override
  Future<DanmakuPage> danmaku(
    PlaybackPlan plan, {
    required int startMs,
    required int durationMs,
  }) async {
    calls++;
    if (calls <= failuresBeforeSuccess) {
      throw Exception('偶发超时');
    }
    final raw = startMs + danmakuWindowMs;
    return DanmakuPage(
      episodeId: plan.danmakuId,
      startMs: startMs,
      nextMs: raw <= durationMs ? raw : durationMs,
      items: [
        DanmakuItem(id: 'c$calls', text: '第 $calls 次', timeMs: startMs + 1000),
      ],
    );
  }
}

PlaybackPlan _plan([String id = '7001']) => PlaybackPlan(
  url: 'http://127.0.0.1/$id',
  session: 'session-$id',
  danmakuId: id,
);

/// 统一的播放状态：5 分钟时长、已出画面。
void _feed(DanmakuController controller, {int positionMs = 0, bool playing = true}) {
  controller.update(
    position: Duration(milliseconds: positionMs),
    duration: const Duration(minutes: 5),
    speed: 1,
    playing: playing,
    buffering: false,
    foreground: true,
    available: true,
  );
}

void main() {
  testWidgets('首次加载成功即有弹幕', (tester) async {
    final repository = _DanmakuRepository();
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    expect(repository.calls, 1);
    expect(controller.items, hasLength(1));
    expect(controller.canRetry, isFalse);
    controller.dispose();
  });

  testWidgets('首次失败不打扰用户，自己重试后直接出弹幕', (tester) async {
    final repository = _DanmakuRepository(failuresBeforeSuccess: 1);
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    expect(repository.calls, 1);
    expect(controller.items, isEmpty);
    // 0.8.22：第一次失败只是瞬时的，不该立刻亮"加载失败"。
    expect(controller.canRetry, isFalse);
    expect(controller.status, '正在加载弹幕');

    // 关键点：这里**不再喂任何 update**，完全靠退避定时器自己醒来。
    clock.advance(const Duration(milliseconds: 1500));
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pump();
    expect(repository.calls, 2);
    expect(controller.items, hasLength(1));
    expect(controller.canRetry, isFalse);
    controller.dispose();
  });

  testWidgets('连续失败两次才提示可重试', (tester) async {
    final repository = _DanmakuRepository(failuresBeforeSuccess: 2);
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    expect(controller.canRetry, isFalse);
    clock.advance(const Duration(milliseconds: 1500));
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pump();
    expect(repository.calls, 2);
    expect(controller.canRetry, isTrue);
    expect(controller.status, '弹幕加载失败，可重试');
    controller.dispose();
  });

  testWidgets('手动重试清掉退避立即再取', (tester) async {
    final repository = _DanmakuRepository(failuresBeforeSuccess: 2);
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller, playing: false);
    await tester.pump();
    clock.advance(const Duration(milliseconds: 1500));
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pump();
    expect(controller.canRetry, isTrue);
    controller.retry();
    await tester.pump();
    expect(repository.calls, 3);
    expect(controller.items, hasLength(1));
    expect(controller.canRetry, isFalse);
    controller.dispose();
  });

  testWidgets('时长抖动 1 秒内不清空已载入的弹幕', (tester) async {
    final repository = _DanmakuRepository();
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    expect(controller.items, hasLength(1));
    clock.advance(const Duration(milliseconds: 500));
    controller.update(
      position: const Duration(milliseconds: 500),
      duration: const Duration(minutes: 5, milliseconds: 300),
      speed: 1,
      playing: true,
      buffering: false,
      foreground: true,
      available: true,
    );
    await tester.pump();
    expect(controller.items, hasLength(1));
    expect(repository.calls, 1);
    controller.dispose();
  });

  testWidgets('换集时清空上一集已载入的弹幕', (tester) async {
    final repository = _DanmakuRepository();
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    expect(controller.items, hasLength(1));
    controller.setPlan(_plan('7002'));
    expect(controller.items, isEmpty);
    controller.dispose();
  });

  testWidgets('播放位置 tick 不再反复通知界面（0.8.47）', (tester) async {
    final repository = _DanmakuRepository();
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    _feed(controller);
    await tester.pump();
    var notifications = 0;
    controller.addListener(() => notifications++);
    // 4 秒 40 个位置 tick：以前每次 update 都 notifyListeners，弹幕层跟着
    // 重建 40 次；现在只有状态真变了才通知，普通推进靠自算时间轴。
    for (var i = 1; i <= 40; i++) {
      clock.advance(const Duration(milliseconds: 100));
      _feed(controller, positionMs: i * 100);
    }
    expect(notifications, 0);
    expect(controller.timelinePositionMs, greaterThanOrEqualTo(4000));
    controller.dispose();
  });

  testWidgets('缓冲中不发弹幕请求，恢复播放后再取（0.8.47）', (tester) async {
    final repository = _DanmakuRepository();
    final clock = _Clock();
    final controller = DanmakuController(repository, now: clock.call)
      ..setPlan(_plan());
    controller.update(
      position: Duration.zero,
      duration: const Duration(minutes: 5),
      speed: 1,
      playing: true,
      buffering: true,
      foreground: true,
      available: true,
    );
    await tester.pump();
    expect(repository.calls, 0);
    controller.update(
      position: Duration.zero,
      duration: const Duration(minutes: 5),
      speed: 1,
      playing: true,
      buffering: false,
      foreground: true,
      available: true,
    );
    await tester.pump();
    expect(repository.calls, 1);
    expect(controller.items, hasLength(1));
    controller.dispose();
  });
}
