const MILLISECONDS_PER_DAY = 86400000;
const PAGE_SIZE = 24;
const currentDate = new Date();
const TODAY = [
  currentDate.getFullYear(),
  String(currentDate.getMonth() + 1).padStart(2, '0'),
  String(currentDate.getDate()).padStart(2, '0'),
].join('-');

const categories = [
  { id: 'all', label: '全部' },
  { id: 'food', label: '吃喝玩乐' },
  { id: 'bank', label: '银行支付' },
  { id: 'flash', label: '闪购零售' },
  { id: 'travel', label: '酒旅出行' },
  { id: 'ride', label: '打车公交' },
  { id: 'leisure', label: '电影玩乐' },
  { id: 'phone', label: '话费会员' },
  { id: 'fuel', label: '加油充电' },
  { id: 'delivery', label: '快递寄件' },
  { id: 'shopping', label: '电商购物' },
  { id: 'new', label: '新客福利' },
];

let activities = [];
let provinces = [];
let pageData = { total: 0, valid: 0, counts: {}, platforms: [], hot: [] };
let pendingRequest;
let searchTimer;

let backendAvailable = false;

const state = {
  category: 'all',
  region: 'all',
  city: 'all',
  platform: 'all',
  query: '',
  sort: 'fresh',
  onlyFresh: false,
  onlyFavorites: false,
  page: 1,
  favorites: new Set(JSON.parse(localStorage.getItem('saving-radar-favorites') || '[]')),
};

const els = {
  envTag: document.querySelector('.env-tag'),
  activityGrid: document.querySelector('#activity-grid'),
  emptyState: document.querySelector('#empty-state'),
  categoryTabs: document.querySelector('#category-tabs'),
  mobileFilterToggle: document.querySelector('#mobile-filter-toggle'),
  filterControls: document.querySelector('#filter-controls'),
  searchInput: document.querySelector('#search-input'),
  clearSearch: document.querySelector('#clear-search'),
  regionSelect: document.querySelector('#region-select'),
  citySelect: document.querySelector('#city-select'),
  regionStatus: document.querySelector('#region-status'),
  platformSelect: document.querySelector('#platform-select'),
  sortSelect: document.querySelector('#sort-select'),
  resetFilters: document.querySelector('#reset-filters'),
  emptyReset: document.querySelector('#empty-reset'),
  resultCount: document.querySelector('#result-count'),
  verifiedCount: document.querySelector('#verified-count'),
  listHeadingText: document.querySelector('#list-heading-text'),
  activeFilters: document.querySelector('#active-filters'),
  expiringList: document.querySelector('#expiring-list'),
  loadMoreWrap: document.querySelector('#load-more-wrap'),
  loadMoreBtn: document.querySelector('#load-more-btn'),
  backToTop: document.querySelector('#back-to-top'),
  modalBackdrop: document.querySelector('#modal-backdrop'),
  modalContent: document.querySelector('#modal-content'),
  modalClose: document.querySelector('#modal-close'),
  toast: document.querySelector('#toast'),
  favoriteToggle: document.querySelector('#favorite-toggle'),
  favoriteCount: document.querySelector('#favorite-count'),
  freshToggle: document.querySelector('#fresh-toggle'),
  installButtons: document.querySelectorAll('[data-install]'),
};

function isWeChatBrowser() {
  return /MicroMessenger/i.test(navigator.userAgent);
}

function isIOSDevice() {
  return /iPhone|iPad|iPod/i.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
}

function isMobileDevice() {
  return /Android|iPhone|iPad|iPod|Mobile|MicroMessenger/i.test(navigator.userAgent) || window.innerWidth <= 768;
}

function isStandalonePWA() {
  return window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
}

function formatDate(date) {
  if (!date || !date.includes('-')) return '待确认';
  const [, month, day] = date.split('-');
  return `${month}.${day}`;
}

function daysUntil(date) {
  if (!date) return 999;
  const today = new Date(`${TODAY}T00:00:00`);
  const target = new Date(`${date}T00:00:00`);
  return Math.ceil((target - today) / MILLISECONDS_PER_DAY);
}

function escapeHTML(value) {
  return String(value ?? '').replace(/[&<>'"]/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', "'": '&#39;', '"': '&quot;' }[char]));
}

function getStatus(activity) {
  const remaining = daysUntil(activity.expires);
  if (remaining < 0) return { label: '已过期', className: 'badge-pending' };
  if (remaining <= 3) return { label: `剩 ${remaining} 天`, className: 'badge-fresh' };
  if (activity.status === 'pending') return { label: '待核验', className: 'badge-pending' };
  return { label: '有效', className: 'badge-valid' };
}

function platformClass(type) { return `platform-${type || 'travel'}`; }
function platformInitial(platform) { return (platform || '优').slice(0, 1); }

function renderPlatformIcon(activity) {
  const fallback = `<span class="platform-logo ${platformClass(activity.platformType)}"${activity.icon ? ' style="display:none"' : ''}>${escapeHTML(platformInitial(activity.platform))}</span>`;
  if (!activity.icon) return fallback;
  return `<img class="platform-logo-img" src="${escapeHTML(activity.icon)}" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer" onerror="this.style.display='none';if(this.nextElementSibling)this.nextElementSibling.style.display='grid';">${fallback}`;
}

function renderAmountTag(activity) {
  if (activity.amount > 0) {
    return `<span class="amount-tag">省 ¥${activity.amount}</span>`;
  }
  if (activity.discountLabel) {
    return `<span class="amount-tag amount-tag-label">${escapeHTML(activity.discountLabel)}</span>`;
  }
  return '';
}

function renderCategoryTabs() {
  els.categoryTabs.innerHTML = categories.map(category => {
    const count = pageData.counts[category.id] || 0;
    return `
      <button class="tab-btn" data-category="${category.id}" type="button" aria-pressed="${state.category === category.id}">
        <span>${category.label}</span>
        <span class="tab-count">${count}</span>
      </button>
    `;
  }).join('');
}

function selectedProvince() {
  return provinces.find(province => province.code === state.region);
}

function selectedCity() {
  return selectedProvince()?.cities.find(city => city.code === state.city);
}

function regionLabel() {
  if (state.region === 'national') return '全国通用';
  return selectedCity()?.name || selectedProvince()?.name || '全部地区';
}

function cityInfo(city) {
  const labels = {
    unmapped: '待接入',
    unauthorized: '待授权',
    waiting: '待同步',
    failed: city.count ? `同步失败 · 保留 ${city.count} 张` : '同步失败',
    empty: '暂无本地券',
    available: `${city.count} 张本地券`,
  };
  return labels[city.status] || '待接入';
}

function renderSelects() {
  const province = selectedProvince();
  const cities = province?.cities || [];
  const options = (list, label) => list.map(item =>
    `<option value="${escapeHTML(item.code)}">${escapeHTML(label(item))}</option>`
  ).join('');
  els.regionSelect.innerHTML = '<option value="all">全部地区</option><option value="national">全国通用</option>' +
    options(provinces, item => item.name);
  els.regionSelect.value = state.region;
  const municipality = cities.length === 1 && cities[0].code === province.code;
  els.citySelect.hidden = !province || municipality;
  els.citySelect.innerHTML = '<option value="all">全部城市</option>' +
    options(cities, city => `${city.name} · ${cityInfo(city)}`);
  els.citySelect.value = state.city;

  const city = municipality ? cities[0] : selectedCity();
  const stats = province?.stats;
  els.regionStatus.hidden = !province;
  if (city) {
    els.regionStatus.textContent = `${city.name} · ${cityInfo(city)}`;
  } else if (province) {
    const segments = [
      [stats.withDeals, '有券'], [stats.empty, '暂无本地券'],
      [stats.failed, '同步失败'], [stats.awaitingAuthorization, '待授权'],
      [stats.waiting, '待同步'], [stats.unmapped, '待接入'],
    ];
    els.regionStatus.textContent = province.name + ' · ' +
      segments.filter(([count]) => count > 0).map(([count, label]) => `${count} 个地区${label}`).join('，');
  }

  const names = new Set(pageData.platforms);
  if (state.platform !== 'all') names.add(state.platform);
  const platforms = ['all', ...[...names].sort((a, b) => a.localeCompare(b, 'zh-CN'))];
  els.platformSelect.innerHTML = platforms.map(name =>
    `<option value="${escapeHTML(name)}">${name === 'all' ? '全部平台' : escapeHTML(name)}</option>`
  ).join('');
  els.platformSelect.value = state.platform;
}

function activityRegion(activity, full = false) {
  const names = activity.region || [];
  if (!names.length || activity.regionScope === 'unknown') return '地区待确认';
  if (full || names.length <= 2) return names.join('、');
  return `${names.slice(0, 2).join('、')}等 ${names.length} 地`;
}

function lookupActivity(id) {
  return activities.find(item => item.id === id) || pageData.hot.find(item => item.id === id);
}

function renderCard(activity) {
  const status = getStatus(activity);
  const favorite = state.favorites.has(activity.id);
  const tagItems = (activity.tags || []).filter(tag => !/推广|联盟|佣金|返佣|接口直达/.test(tag));
  const tags = tagItems.slice(0, 4).map(tag => `<span class="card-tag">${escapeHTML(tag)}</span>`).join('');
  const amountHtml = renderAmountTag(activity);
  const actionLabel = (activity.link || activity.needConvert) ? '去领券' : (activity.code ? '复制口令' : '查看步骤');
  const hotMeta = activity.clickCount > 0 ? `<span><strong>${activity.clickCount}</strong> 次点击</span>`
    : activity.expires ? `<span>截止 <strong>${formatDate(activity.expires)}</strong></span>` : '<span>有效期以领券页为准</span>';

  return `
    <article class="activity-card" data-id="${escapeHTML(activity.id)}">
      <div class="card-head">
        <div class="platform-info">
          ${renderPlatformIcon(activity)}
          <span class="platform-name">${escapeHTML(activity.platform)}</span>
        </div>
        <div class="card-head-right">
          <span class="badge ${status.className}">${status.label}</span>
          <button class="favorite-btn ${favorite ? 'active' : ''}" data-action="favorite" type="button" aria-label="${favorite ? '取消收藏' : '收藏'}">${favorite ? '★' : '☆'}</button>
        </div>
      </div>

      <div class="card-title-row">
        <h3>${escapeHTML(activity.title)}</h3>
        ${amountHtml}
      </div>

      <p class="card-desc">${escapeHTML(activity.description)}</p>
      <div class="card-tags">${tags}</div>

      <div class="card-meta">
        <span>适用 <strong>${escapeHTML(activityRegion(activity))}</strong></span>
        ${hotMeta}
      </div>

      <div class="card-actions">
        <button class="btn-primary" data-action="primary" type="button">${actionLabel}</button>
        <button class="btn-secondary" data-action="detail" type="button">详情</button>
        <button class="btn-text" data-action="feedback" type="button">失效反馈</button>
      </div>
    </article>
  `;
}

function renderHotList() {
  const hot = pageData.hot;
  els.expiringList.closest('.panel').hidden = hot.length === 0;
  els.expiringList.innerHTML = hot.map(item => {
    let badgeText = '热门';
    if (item.clickCount > 0) {
      badgeText = `${item.clickCount} 人领`;
    } else if (item.amount > 0) {
      badgeText = `省 ¥${item.amount}`;
    } else if (item.discountLabel) {
      badgeText = item.discountLabel;
    }
    return `
      <li>
        <button class="expiring-item" type="button" data-open-id="${escapeHTML(item.id)}">
          <span class="expiring-info">
            <strong>${escapeHTML(item.title)}</strong>
            <span>${escapeHTML(item.platform)} · ${escapeHTML(activityRegion(item))}</span>
          </span>
          <span class="expiring-days">${escapeHTML(badgeText)}</span>
        </button>
      </li>
    `;
  }).join('');
}

function updateMobileFilterBadge() {
  if (!els.mobileFilterToggle) return;
  let activeCount = 0;
  if (state.region !== 'all') activeCount += 1;
  if (state.platform !== 'all') activeCount += 1;
  if (state.sort !== 'fresh') activeCount += 1;
  els.mobileFilterToggle.textContent = activeCount > 0 ? `筛选(${activeCount})` : '筛选';
  els.mobileFilterToggle.classList.toggle('has-active', activeCount > 0);
}

function renderActiveFilters() {
  const filters = [];
  if (state.query) filters.push(['关键词', state.query, () => { state.query = ''; els.searchInput.value = ''; }]);
  if (state.category !== 'all') filters.push(['场景', categories.find(item => item.id === state.category)?.label || state.category, () => { state.category = 'all'; }]);
  if (state.region !== 'all') filters.push(['地区', regionLabel(), () => { state.region = 'all'; state.city = 'all'; }]);
  if (state.platform !== 'all') filters.push(['平台', state.platform, () => { state.platform = 'all'; }]);
  if (state.onlyFresh) filters.push(['筛选', '今日上新', () => { state.onlyFresh = false; }]);
  if (state.onlyFavorites) filters.push(['列表', '我的收藏', () => { state.onlyFavorites = false; }]);

  const hasFilters = filters.length > 0;
  els.activeFilters.hidden = !hasFilters;
  els.resetFilters.hidden = !hasFilters;
  els.activeFilters.innerHTML = filters.map(([, label], index) => `<span class="active-filter">${escapeHTML(label)} <button type="button" data-filter-index="${index}" aria-label="移除筛选">×</button></span>`).join('');
  els.activeFilters._clearers = filters.map(item => item[2]);
  updateMobileFilterBadge();
}

function render() {
  renderCategoryTabs();
  renderSelects();
  renderHotList();
  els.activityGrid.innerHTML = activities.map(renderCard).join('');
  const emptyTitle = els.emptyState.querySelector('.empty-title');
  const emptyDesc = els.emptyState.querySelector('.empty-desc');
  emptyTitle.textContent = '没有找到符合条件的活动';
  emptyDesc.textContent = '可以换个关键词，或者放宽平台筛选。';
  if (state.region !== 'all' && !state.query && !state.onlyFavorites && !state.onlyFresh &&
      state.category === 'all' && state.platform === 'all') {
    emptyTitle.textContent = state.region === 'national' ? '暂无全国通用活动' : `${regionLabel()}暂无可用活动`;
    const city = selectedCity() || selectedProvince()?.cities.find(item => item.code === state.region);
    const hints = {
      failed: '本次同步失败，稍后会自动重试。',
      unauthorized: '美团联盟待授权，暂时无法查询本地券。可在「全部地区」查看其他活动。',
      unmapped: '该地区的本地券采集待接入。可在「全部地区」查看其他活动。',
      waiting: '本地券待同步。可在「全部地区」查看其他活动。',
    };
    emptyDesc.textContent = hints[city?.status] || '只有明确适用于所选地区的优惠才会出现在这里。地区待确认的活动可在「全部地区」查看。';
  }
  els.emptyState.hidden = pageData.total > 0;
  els.resultCount.textContent = pageData.total;
  els.verifiedCount.textContent = pageData.valid;
  const remaining = pageData.total - activities.length;
  if (els.loadMoreWrap && els.loadMoreBtn) {
    els.loadMoreWrap.hidden = remaining <= 0;
    if (remaining > 0) {
      els.loadMoreBtn.textContent = `加载更多活动（还有 ${remaining} 条）`;
    }
  }

  const categoryLabel = categories.find(category => category.id === state.category)?.label || '全部活动';
  els.listHeadingText.textContent = state.onlyFavorites ? '我的收藏' : state.onlyFresh ? '今日上新' : (state.category === 'all' ? '全部活动' : categoryLabel);
  els.clearSearch.hidden = !state.query;
  els.sortSelect.value = state.sort;
  els.favoriteToggle.classList.toggle('active', state.onlyFavorites);
  els.favoriteCount.textContent = state.favorites.size;
  els.freshToggle.classList.toggle('active', state.onlyFresh);
  renderActiveFilters();
}

function resetPaginationAndRender() {
  loadActivities();
}

function showToast(message) {
  els.toast.textContent = message;
  els.toast.classList.add('show');
  window.clearTimeout(showToast.timer);
  showToast.timer = window.setTimeout(() => els.toast.classList.remove('show'), 2200);
}

function openModal(content) {
  els.modalContent.innerHTML = content;
  els.modalBackdrop.hidden = false;
  document.body.style.overflow = 'hidden';
  els.modalClose.focus();
}

function closeModal() {
  els.modalBackdrop.hidden = true;
  document.body.style.overflow = '';
}

function detailContent(activity) {
  const status = getStatus(activity);
  const amountBadge = activity.amount > 0
    ? `<span>参考优惠 ¥${activity.amount}</span>`
    : (activity.discountLabel ? `<span>优惠 ${escapeHTML(activity.discountLabel)}</span>` : '');
  const codeBlock = activity.code
    ? `<div class="modal-code"><code>${escapeHTML(activity.code)}</code><button class="btn-secondary" type="button" data-modal-copy="${escapeHTML(activity.id)}">复制口令</button></div>`
    : '';
  const goButton = (activity.link || activity.needConvert)
    ? `<button class="btn-primary" type="button" data-modal-go="${escapeHTML(activity.id)}">去领券</button>`
    : '';
  const steps = Array.isArray(activity.steps) && activity.steps.length > 0
    ? activity.steps
    : ['打开活动入口并核对当前地区与用户资格', '付款前确认收银台实际抵扣金额'];
  return `
    <span class="modal-kicker">${escapeHTML(activity.platform)} · ${status.label}</span>
    <h2 id="modal-title">${escapeHTML(activity.title)}</h2>
    <p>${escapeHTML(activity.description)}</p>
    <div class="modal-meta">
      ${amountBadge}
      <span>适用 ${escapeHTML(activityRegion(activity, true))}</span>
      <span>${activity.expires ? '截止 ' + formatDate(activity.expires) : '有效期以领券页为准'}</span>
      <span>更新 ${formatDate(activity.updated)}</span>
    </div>
    ${codeBlock}
    <h3>参与步骤</h3>
    <ol class="modal-steps">${steps.map(step => `<li>${escapeHTML(step)}</li>`).join('')}</ol>
    <p class="modal-note">${escapeHTML(activity.note || '领券前请核对官方页面实时规则与适用地区，实际抵扣以结算页为准。')}</p>
    <div class="modal-actions">
      ${goButton}
      <button class="${goButton ? 'btn-secondary' : 'btn-primary'}" type="button" data-modal-feedback="${escapeHTML(activity.id)}">反馈失效</button>
      <button class="btn-secondary" type="button" data-modal-favorite="${escapeHTML(activity.id)}">${state.favorites.has(activity.id) ? '取消收藏' : '加入收藏'}</button>
    </div>
  `;
}

function openDetail(activity) { openModal(detailContent(activity)); }

function openFeedback(activity) {
  const hint = backendAvailable
    ? '反馈将提交至后台；同一活动 24 小时内收到 3 位不同用户反馈后会自动标记为「待核验」。'
    : '当前未连接后台，反馈将暂存在本地浏览器中。';
  openModal(`
    <span class="modal-kicker">活动反馈</span>
    <h2 id="modal-title">反馈「${escapeHTML(activity.title)}」</h2>
    <p>${hint}</p>
    <form class="feedback-form" id="feedback-form">
      <textarea id="feedback-text" placeholder="说明具体问题，例如：活动已结束、地区不符、口令失效、门槛变更"></textarea>
      <button class="btn-primary" type="submit">提交反馈</button>
    </form>
  `);
  document.querySelector('#feedback-form').addEventListener('submit', async event => {
    event.preventDefault();
    const text = document.querySelector('#feedback-text').value.trim();
    if (backendAvailable) {
      try {
        const res = await fetch('/api/feedback', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ id: activity.id, text }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          showToast(data.error || '提交失败，请稍后再试');
          return;
        }
        if (data.autoPending) {
          activity.status = 'pending';
          render();
        }
        closeModal();
        showToast(data.message || '反馈已提交');
        return;
      } catch (_) {
        // Fall back to local storage if backend is temporarily unreachable.
      }
    }
    const reports = JSON.parse(localStorage.getItem('saving-radar-reports') || '[]');
    reports.push({ id: activity.id, text, time: new Date().toISOString() });
    localStorage.setItem('saving-radar-reports', JSON.stringify(reports));
    closeModal();
    showToast('反馈已记录');
  });
}

function openInfoModal(type) {
  if (type === 'guide' && inProductView()) {
    openModal(`
      <span class="modal-kicker">使用说明</span>
      <h2 id="modal-title">查找优惠单品</h2>
      <ol class="modal-steps">
        <li>输入商品名，选择京东、拼多多或淘宝，查看商品价格和店铺信息。</li>
        <li>点开单品，核对店铺和规格，选择去平台购买或复制商品链接。</li>
        <li>在「优惠活动」里可以继续查找外卖、打车、酒店等场景的优惠券。</li>
      </ol>
      <p class="modal-note">下单前请核对商品规格、优惠条件和实付金额。</p>
    `);
    return;
  }
  if (type === 'guide') {
    openModal(`
      <span class="modal-kicker">使用说明</span>
      <h2 id="modal-title">怎么用省钱雷达领券</h2>
      <ol class="modal-steps">
        <li>直接在顶部搜索平台、场景或关键词，或点击分类标签快速定位。</li>
        <li>银行活动会直达银行官网规则页；其他活动点击「去领券」可直接跳转官方页；微信内打开支持长按小程序码识别领券。</li>
        <li>电脑端点击「去领券」可微信扫码直达小程序，或点击打开 H5 领券页。</li>
      </ol>
      <p class="modal-note">付款前请以官方页面与收银台实际抵扣金额为准。</p>
    `);
  } else if (type === 'changelog') {
    openModal(`
      <span class="modal-kicker">版本记录</span>
      <h2 id="modal-title">省钱雷达更新日志</h2>
      <ol class="modal-steps">
        <li>v1.1：上线官方品牌图标、热门领券榜、电脑/微信双端领券与手机端专项适配。</li>
        <li>v1.0：上线实时领券入口与活动失效自动核验机制。</li>
      </ol>
    `);
  } else if (type === 'feedback-guide') {
    openModal(`
      <span class="modal-kicker">反馈说明</span>
      <h2 id="modal-title">发现活动失效怎么办</h2>
      <p>点击任意卡片右下角的「失效反馈」，说明原因（如名额抢光、地区限制变更、链接打不开）即可提交。</p>
      <p class="modal-note">同一活动 24 小时内收到多位用户有效反馈后，系统会自动将其标记为「待核验」并提醒更新。</p>
    `);
  } else if (type === 'disclaimer') {
    openModal(`
      <span class="modal-kicker">使用与免责声明</span>
      <h2 id="modal-title">核对官方规则后下单</h2>
      <p>本站仅聚合整理公开优惠领券入口，不向用户收取任何费用；所有活动的地区范围、用户资格、名额与有效期均以平台或商家官方页面为准。</p>
      <p class="modal-note">请勿向任何非官方页面提交银行卡密码或短信验证码。</p>
    `);
  } else if (type === 'ios-install') {
    openModal(`
      <span class="modal-kicker">添加到主屏幕</span>
      <h2 id="modal-title">在 iPhone / iPad 上安装省钱雷达</h2>
      <ol class="modal-steps">
        <li>请确保当前使用 Safari 浏览器打开本页面。</li>
        <li>点击屏幕底部的「分享」按钮（方框带向上箭头图标）。</li>
        <li>向下滑动菜单，点击「添加到主屏幕」，再点右上角「添加」即可像 App 一样一键打开。</li>
      </ol>
    `);
  }
}

function toggleFavorite(activity) {
  if (state.favorites.has(activity.id)) {
    state.favorites.delete(activity.id);
    showToast('已取消收藏');
  } else {
    state.favorites.add(activity.id);
    showToast('已加入收藏');
  }
  localStorage.setItem('saving-radar-favorites', JSON.stringify([...state.favorites]));
  if (state.onlyFavorites) resetPaginationAndRender();
  else render();
}

function resetFilters() {
  state.category = 'all';
  state.region = 'all';
  state.city = 'all';
  state.platform = 'all';
  state.query = '';
  state.sort = 'fresh';
  state.onlyFresh = false;
  state.onlyFavorites = false;
  els.searchInput.value = '';
  resetPaginationAndRender();
}

function copyText(text) {
  if (navigator.clipboard?.writeText) return navigator.clipboard.writeText(text);
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.style.position = 'fixed';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);
  textarea.select();
  document.execCommand('copy');
  textarea.remove();
  return Promise.resolve();
}

async function resolveConvert(activity) {
  if (!backendAvailable) {
    return { code: activity.code, link: activity.link };
  }
  return requestConversion(activity.id);
}

async function requestConversion(id) {
  const res = await fetch('/api/convert', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || '获取商品链接失败');
  }
  return data;
}

function openMiniCodeModal(activity, converted, isWeChat) {
  const tip = isWeChat
    ? '长按识别下方小程序码即可直达官方领券页，最稳定不易拦截。'
    : (isMobileDevice()
      ? '截图保存后用微信「扫一扫」识别下方小程序码，或直接点击下方按钮打开 H5 领券页。'
      : '微信扫一扫下方小程序码即可用手机直接领券，也可以直接点击下方按钮打开网页版领券页。');
  const linkBtn = converted.link
    ? `<a class="btn-primary modal-link-btn" href="${escapeHTML(converted.link)}" ${isWeChat ? '' : 'target="_blank" rel="noopener noreferrer"'}>打开 H5 领券页</a>`
    : '';
  const copyBtn = converted.code
    ? `<button class="btn-secondary" type="button" data-modal-copy="${escapeHTML(activity.id)}">复制口令</button>`
    : '';
  openModal(`
    <span class="modal-kicker">${escapeHTML(activity.platform)} · ${isWeChat ? '长按领券' : '扫码领券'}</span>
    <h2 id="modal-title">${escapeHTML(activity.title)}</h2>
    <p>${tip}</p>
    <div class="qr-box">
      <img src="${escapeHTML(converted.miniCode)}" alt="${escapeHTML(activity.title)}小程序码" />
      <span>${isWeChat ? '长按图片 → 识别图中小程序码' : '微信扫一扫直达官方领券页'}</span>
    </div>
    <p class="modal-note">实际优惠额度、门槛与使用规则以官方页面为准。</p>
    <div class="modal-actions">${linkBtn}${copyBtn}</div>
  `);
}

async function triggerPrimaryAction(activity) {
  if (!activity.link && !activity.code && !activity.needConvert) {
    openDetail(activity);
    return;
  }
  try {
    showToast('正在获取最新领券入口...');
    const converted = await resolveConvert(activity);
    if (backendAvailable) {
      activity.clickCount = (activity.clickCount || 0) + 1;
      renderHotList();
    }

    const inWeChat = isWeChatBrowser();
    const onMobile = isMobileDevice();

    if (inWeChat) {
      if (converted.miniCode) {
        openMiniCodeModal(activity, converted, true);
        return;
      }
      if (converted.link) {
        if (converted.code) copyText(converted.code).catch(() => {});
        window.location.href = converted.link;
        return;
      }
    } else if (onMobile) {
      if (converted.link) {
        if (converted.code) copyText(converted.code).catch(() => {});
        window.location.href = converted.link;
        return;
      }
      if (converted.miniCode) {
        openMiniCodeModal(activity, converted, false);
        return;
      }
    } else {
      if (converted.miniCode) {
        openMiniCodeModal(activity, converted, false);
        return;
      }
      if (converted.link) {
        window.open(converted.link, '_blank', 'noopener,noreferrer');
        if (converted.code) {
          copyText(converted.code).catch(() => {});
          showToast('已打开领券页并复制口令');
        } else {
          showToast(converted.cached ? '已打开领券页面' : '已生成最新领券链接');
        }
        return;
      }
    }

    if (converted.code) {
      await copyText(converted.code);
      showToast('口令已复制');
      return;
    }
    openDetail(activity);
  } catch (err) {
    showToast(err.message || '操作失败，请稍后再试');
  }
}

function handleActivityAction(event) {
  const target = event.target.closest('[data-action]');
  if (!target) return;
  const card = target.closest('[data-id]');
  const activity = lookupActivity(card?.dataset.id);
  if (!activity) return;
  const action = target.dataset.action;
  if (action === 'favorite') toggleFavorite(activity);
  if (action === 'detail') openDetail(activity);
  if (action === 'feedback') openFeedback(activity);
  if (action === 'primary') triggerPrimaryAction(activity);
}

function bindEvents() {
  els.categoryTabs.addEventListener('click', event => {
    const button = event.target.closest('[data-category]');
    if (!button) return;
    state.category = button.dataset.category;
    resetPaginationAndRender();
  });
  els.searchInput.addEventListener('input', handleSearch);
  els.clearSearch.addEventListener('click', () => {
    els.searchInput.value = '';
    handleSearch();
    els.searchInput.focus();
  });
  els.regionSelect.addEventListener('change', event => {
    state.region = event.target.value;
    state.city = 'all';
    state.platform = 'all';
    renderSelects();
    resetPaginationAndRender();
  });
  els.citySelect.addEventListener('change', event => {
    state.city = event.target.value;
    state.platform = 'all';
    resetPaginationAndRender();
  });
  els.platformSelect.addEventListener('change', event => { state.platform = event.target.value; resetPaginationAndRender(); });
  els.sortSelect.addEventListener('change', event => { state.sort = event.target.value; resetPaginationAndRender(); });
  els.resetFilters.addEventListener('click', resetFilters);
  els.emptyReset.addEventListener('click', resetFilters);
  els.activityGrid.addEventListener('click', handleActivityAction);

  if (els.mobileFilterToggle && els.filterControls) {
    els.mobileFilterToggle.addEventListener('click', () => {
      const open = els.filterControls.classList.toggle('open');
      els.mobileFilterToggle.setAttribute('aria-expanded', String(open));
      els.mobileFilterToggle.classList.toggle('open', open);
    });
  }

  if (els.loadMoreBtn) {
    els.loadMoreBtn.addEventListener('click', () => {
      loadActivities(state.page + 1);
    });
  }

  if (els.backToTop) {
    window.addEventListener('scroll', () => {
      els.backToTop.hidden = window.scrollY < 420;
    }, { passive: true });
    els.backToTop.addEventListener('click', () => {
      window.scrollTo({ top: 0, behavior: 'smooth' });
    });
  }

  els.favoriteToggle.addEventListener('click', () => {
    state.onlyFavorites = !state.onlyFavorites;
    if (state.onlyFavorites) state.onlyFresh = false;
    resetPaginationAndRender();
  });
  els.freshToggle.addEventListener('click', () => {
    state.onlyFresh = !state.onlyFresh;
    if (state.onlyFresh) state.onlyFavorites = false;
    resetPaginationAndRender();
  });

  els.expiringList.addEventListener('click', event => {
    const button = event.target.closest('[data-open-id]');
    if (!button) return;
    const activity = lookupActivity(button.dataset.openId);
    if (activity) openDetail(activity);
  });

  document.querySelector('#show-guide').addEventListener('click', () => openInfoModal('guide'));
  document.querySelector('#show-changelog').addEventListener('click', () => openInfoModal('changelog'));
  document.querySelector('#feedback-guide').addEventListener('click', () => openInfoModal('feedback-guide'));
  document.querySelector('#show-disclaimer').addEventListener('click', () => openInfoModal('disclaimer'));
  document.querySelectorAll('[data-open-modal]').forEach(btn => {
    btn.addEventListener('click', () => openInfoModal(btn.dataset.openModal));
  });

  els.modalClose.addEventListener('click', closeModal);
  els.modalBackdrop.addEventListener('click', event => { if (event.target === els.modalBackdrop) closeModal(); });
  document.addEventListener('keydown', event => { if (event.key === 'Escape' && !els.modalBackdrop.hidden) closeModal(); });

  els.activeFilters.addEventListener('click', event => {
    const button = event.target.closest('[data-filter-index]');
    if (!button) return;
    els.activeFilters._clearers[Number(button.dataset.filterIndex)]();
    resetPaginationAndRender();
  });

  els.modalContent.addEventListener('click', event => {
    const goButton = event.target.closest('[data-modal-go]');
    if (goButton) {
      const activity = lookupActivity(goButton.dataset.modalGo);
      if (activity) triggerPrimaryAction(activity);
      return;
    }
    const copyButton = event.target.closest('[data-modal-copy]');
    if (copyButton) {
      const activity = lookupActivity(copyButton.dataset.modalCopy);
      if (!activity) return;
      resolveConvert(activity)
        .then(res => copyText(res.code || activity.code))
        .then(() => showToast('口令已复制'))
        .catch(err => showToast(err.message || '复制失败，请手动复制'));
    }
    const feedbackButton = event.target.closest('[data-modal-feedback]');
    if (feedbackButton) {
      const activity = lookupActivity(feedbackButton.dataset.modalFeedback);
      openFeedback(activity);
    }
    const favoriteButton = event.target.closest('[data-modal-favorite]');
    if (favoriteButton) {
      const activity = lookupActivity(favoriteButton.dataset.modalFavorite);
      toggleFavorite(activity);
      closeModal();
    }
  });
}

let deferredInstallPrompt;
function setInstallButtonsHidden(hidden) {
  els.installButtons.forEach(button => { button.hidden = hidden; });
}

setInstallButtonsHidden(isStandalonePWA());
window.addEventListener('beforeinstallprompt', event => {
  event.preventDefault();
  deferredInstallPrompt = event;
  setInstallButtonsHidden(false);
});
for (const button of els.installButtons) {
  button.addEventListener('click', async () => {
    if (deferredInstallPrompt) {
      deferredInstallPrompt.prompt();
      await deferredInstallPrompt.userChoice;
      deferredInstallPrompt = null;
      setInstallButtonsHidden(true);
      return;
    }
    if (isIOSDevice()) {
      openInfoModal('ios-install');
      return;
    }
    showToast('请在浏览器菜单中选择「添加到主屏幕」或「安装应用」');
  });
}

if ('serviceWorker' in navigator) {
  window.addEventListener('load', () => navigator.serviceWorker.register('sw.js').catch(() => {}));
}

async function loadActivities(page = 1) {
  clearTimeout(searchTimer);
  pendingRequest?.abort();
  const request = new AbortController();
  pendingRequest = request;
  const params = new URLSearchParams({
    page, pageSize: PAGE_SIZE, regionCode: state.city === 'all' ? state.region : state.city,
    category: state.category, platform: state.platform, sort: state.sort,
    q: state.query.trim(), fresh: Number(state.onlyFresh),
  });
  if (state.onlyFavorites) {
    params.set('favorites', '1');
    params.set('ids', [...state.favorites].join(','));
  }
  els.loadMoreBtn.disabled = true;
  els.activityGrid.setAttribute('aria-busy', 'true');
  if (page === 1) {
    els.activityGrid.replaceChildren();
    els.expiringList.replaceChildren();
    els.emptyState.hidden = true;
  }
  try {
    const res = await fetch(`/api/activities?${params}`, { cache: 'no-store', signal: request.signal });
    if (!res.ok) throw new Error();
    const payload = await res.json();
    if (request !== pendingRequest) return;
    if (page > 1 && payload.syncedAt !== pageData.syncedAt) return loadActivities();
    const { activities: rows, ...meta } = payload;
    pageData = { ...meta, counts: meta.counts || {}, hot: meta.hot || [], platforms: meta.platforms || [] };
    if (page > 1) {
      const seen = new Set(activities.map(item => item.id));
      activities.push(...rows.filter(item => !seen.has(item.id)));
    } else {
      activities = rows;
    }
    state.page = page;
    backendAvailable = true;
    if (els.envTag) {
      const labels = { live: '实时同步', hybrid: '自动同步', seed: '示例数据' };
      els.envTag.textContent = labels[payload.mode] || '实时同步';
    }
    render();
  } catch (error) {
    if (request.signal.aborted) return;
    if (page === 1) {
      activities = [];
      pageData = { total: 0, valid: 0, counts: {}, hot: [], platforms: [] };
      render();
      els.emptyState.querySelector('.empty-title').textContent = '活动加载失败';
      els.emptyState.querySelector('.empty-desc').textContent = '请检查网络并稍后重试。';
    }
    showToast('活动加载失败，请稍后重试');
  } finally {
    if (request === pendingRequest) {
      els.loadMoreBtn.disabled = false;
      els.activityGrid.removeAttribute('aria-busy');
    }
  }
}

bindEvents();
renderSelects();
initCatalog();
