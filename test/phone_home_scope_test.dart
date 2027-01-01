import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/phone_home.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:shared_preferences_platform_interface/shared_preferences_platform_interface.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const normal = Drama(id: 'hongguo:1', source: 'hongguo', title: '普通剧');
  const blackhole = Drama(id: 'xigua:1', source: 'xigua', title: '黑洞剧');

  Future<LocalStore> create() async {
    SharedPreferences.resetStatic();
    SharedPreferencesStorePlatform.instance =
        InMemorySharedPreferencesStore.withData({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    return store;
  }

  test(
    'scope isolation covers history, favorites and search history',
    () async {
      final store = await create();
      await store.toggleFavorite(normal);
      await store.toggleFavorite(blackhole);
      await store.saveWatch(
        WatchEntry(
          drama: normal,
          episode: 1,
          position: 10,
          duration: 100,
          updatedAt: DateTime.now(),
        ),
      );
      await store.saveWatch(
        WatchEntry(
          drama: blackhole,
          episode: 2,
          position: 10,
          duration: 100,
          updatedAt: DateTime.now(),
        ),
      );
      await store.rememberSearch('普通搜索');

      expect(store.visibleInCurrentScope('hongguo'), isTrue);
      expect(store.visibleInCurrentScope('xigua'), isFalse);
      expect(store.historyInScope.single.drama.id, normal.id);
      expect(store.followDramas.single.id, normal.id);
      expect(store.recentSearches, ['普通搜索']);

      await store.unlockBlackhole(SourceSite.blackholePassword);
      expect(store.visibleInCurrentScope('hongguo'), isFalse);
      expect(store.visibleInCurrentScope('xigua'), isTrue);
      expect(store.historyInScope.single.drama.id, blackhole.id);
      expect(store.followDramas.single.id, blackhole.id);
      expect(store.recentSearches, isEmpty);
      await store.rememberSearch('黑洞搜索');
      expect(store.recentSearches, ['黑洞搜索']);

      await store.setSourceScope(SourceScope.normal);
      expect(store.recentSearches, ['普通搜索']);
    },
    skip: !allSourcesEnabled,
  );

  test(
    'default folder is follow, custom folder is collection',
    () async {
      final store = await create();
      final folder = await store.createFavoriteFolder('周末看');
      await store.toggleFavorite(normal);
      await store.toggleFavorite(
        const Drama(id: 'hema:1', source: 'hema', title: '收藏剧'),
        folderId: folder.id,
      );
      expect(store.followDramas.single.id, normal.id);
      expect(store.collectionDramas.single.id, 'hema:1');
      expect(store.followingDrama('hema:1'), isNull);
      expect(store.followingDrama(normal.id), isNotNull);
    },
    skip: !allSourcesEnabled,
  );

  test('only minor-related categories are blocked on phone home', () {
    // 题材关键字过滤已移除，只剩未成年人相关硬性拦截。
    expect(phoneMinorBlocked('探花'), isFalse);
    expect(phoneMinorBlocked('乱伦'), isFalse);
    expect(phoneMinorBlocked('都市'), isFalse);
    expect(phoneMinorBlocked('萝莉'), isTrue);
    expect(phoneMinorBlocked('校园爱情'), isTrue);
    expect(
      phoneDramaAllowed(
        const Drama(
          id: 'taohua:1',
          source: 'taohua',
          title: 'x',
          category: '学生',
        ),
      ),
      isFalse,
    );
    expect(
      phoneDramaAllowed(
        const Drama(
          id: 'taohua:2',
          source: 'taohua',
          title: 'x',
          category: '探花',
        ),
      ),
      isTrue,
    );
  });
}
