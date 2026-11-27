const fs = require('node:fs');
const assert = require('node:assert/strict');
const html = fs.readFileSync(__dirname + '/web.html', 'utf8');
const script = html.match(/<script>([\s\S]*)<\/script>/)[1];
new Function(script);
const swipe = new Function(script.match(/function swipeDirection[^\n]+/)[0] + ';return swipeDirection')();
const start = { x: 250, y: 300, time: 0, scale: 1 };
for (const [end, expected] of [
  [{ x: 100, y: 305, time: 300, scale: 1 }, 1],
  [{ x: 350, y: 305, time: 300, scale: 1 }, -1],
  [{ x: 230, y: 500, time: 300, scale: 1 }, 0],
  [{ x: 100, y: 300, time: 300, scale: 2 }, 0],
  [{ x: 100, y: 300, time: 300, scale: 1, multi: true }, 0],
  [{ x: 100, y: 300, time: 2000, scale: 1 }, 0],
  [{ x: 230, y: 305, time: 300, scale: 1 }, 0],
]) assert.equal(swipe(start, end), expected);
console.log('JavaScript syntax and 7 swipe cases passed');
const filter = new Function('function fileCategory(item){return item.kind};'+script.match(/function matchesFileFilter[^\n]+/)[0] + ';return matchesFileFilter')();
assert.equal(filter({name:'BOOK.PDF',kind:'document'},'all','.pdf, zip',true),true);
assert.equal(filter({name:'archive.tar.gz',kind:'archive'},'archive','*.tar.gz',true),true);
assert.equal(filter({name:'archive.zip',kind:'archive'},'document','zip',true),false);
assert.equal(filter({name:'README',kind:'file'},'all','',true),true);
assert.equal(filter({name:'README',kind:'file'},'all','pdf',true),false);
assert.equal(filter({name:'folder',kind:'folder'},'document','pdf',true),true);
assert.equal(filter({name:'folder',kind:'folder'},'all','',false),false);
assert.equal(filter({name:'notpdf.exe',kind:'file'},'all','pdf',true),false);
console.log('8 file filtering cases passed');

const extLabel = new Function(script.match(/function extensionLabel[^\n]+/)[0] + ';return extensionLabel')();
assert.equal(extLabel('file.MP4'),'MP4');
assert.equal(extLabel('README'),'FILE');
assert.equal(extLabel('.gitignore'),'FILE');
assert.equal(extLabel('archive.tar.gz'),'GZ');
console.log('4 extension icon cases passed');

const zone = new Function(script.match(/function tapZone[^\n]+/)[0] + ';return tapZone')();
assert.equal(zone(30,0,300),-1);assert.equal(zone(150,0,300),0);assert.equal(zone(270,0,300),1);assert.equal(zone(110,100,300),-1);assert.equal(zone(30,0,0),0);
console.log('5 image tap-zone cases passed');
const bulkToggle = script.match(/function toggleBulkSelection[^\n]+/)[0];
assert.doesNotMatch(bulkToggle, /renderItems\(\)/, 'bulk selection should update the selected tile without rerendering the list');
assert.match(script, /function syncBulkSelectionControls\(\)[^\n]+bulkselectcontrols/);
assert.match(script, /image\/jpeg,image\/png,image\/gif,image\/webp/);
assert.match(script, /input\.value='';input\.disabled=false/);
const pageThumbs = script.match(/function renderPageThumbs\(\)[^\n]+/)[0];
assert.doesNotMatch(pageThumbs, /box\._custom/, 'page thumbnail fallback must not reference an undefined card box');
assert.match(pageThumbs, /\/api\/page\?/);
assert.match(script, /function notify\(msg\)[^\n]+5000/);
assert.match(script, /custom-thumb-badge/);
assert.match(html, /id="indexoverview"[^>]*>색인 현황<\/button><button id="reindex"/);
assert.doesNotMatch(html, /폴더별 상태와 저장 용량은 공유 폴더 관리 표/);
assert.match(html, /id="hidetools"[^>]*>[\s\S]*?id="viewtitle"/);
assert.match(script, /function syncBulkSelectionControls\(\)[^\n]*bulkselectcancel/);
assert.match(html, /#sortdirection\{font-size:17\.6px!important\}\.memo-toggle-arrow\{font-size:13\.6px!important\}/);
assert.match(script, /notificationLog\.length>200\)notificationLog=notificationLog\.slice\(-200\)/);
assert.match(script, /media:notification-instance/);
assert.match(html, /id="notificationbutton"[^>]*알림 로그/);
assert.match(html, /id="clearnotifications"[^>]*>비우기/);
assert.match(html, /#bulkselectregister:not\(:disabled\)\{background:#d9f2dc/);
assert.match(html, /id="viewchoice"[\s\S]*?id="sortby"[\s\S]*?id="showfolders"[\s\S]*?id="recursive"[\s\S]*?id="bulkselectcontrols"[\s\S]*?id="foldercountsrow"/);
console.log('Bulk selection, thumbnail fallback, upload retry and toast checks passed');
const category = new Function('state',script.match(/function fileCategory[^\n]+/)[0]+';return fileCategory')({appearance:{extensions:{mp4:'video',cbz:'archive','tar.gz':'comic',gz:'archive'}}});
assert.equal(category({name:'BOOK.CBZ',kind:'comic'}),'archive');
assert.equal(category({name:'a.tar.gz',kind:'archive'}),'comic');
assert.equal(category({name:'a.unknown',kind:'file'}),'other');
assert.equal(category({name:'folder.mp4',kind:'folder'}),'folder');
console.log('4 configurable classification cases passed');

// Approval notifications follow pending requests, survive tab rebuilds and clear at zero.
let badge = null;
const attrs = {};
const tab = {
  querySelector: () => badge,
  setAttribute: (key, value) => attrs[key] = value,
  append: value => { badge = value; value.remove = () => { badge = null; }; }
};
const badgeState = {};
const updateBadge = new Function('state', '$', 'document', 'allowed', script.match(/function updateApprovalBadge[^\n]+/)[0] + ';return updateApprovalBadge')(
  badgeState, () => ({querySelector: () => tab}), {createElement: () => ({setAttribute(){}})}, () => true
);
updateBadge([{status:'pending'},{status:'approved'},{status:'pending'},{status:'blocked'}]);
assert.equal(badge.textContent,'2');
assert.equal(attrs['aria-label'],'접속 관리 · 승인 대기 2건');
badge = null;
updateBadge();
assert.equal(badge.textContent,'2');
updateBadge([{status:'approved'}]);
assert.equal(badge,null);
assert.equal(attrs['aria-label'],'접속 관리');
updateBadge([]);
assert.equal(badge,null);
console.log('Approval badge count, tab rebuild, and zero-clearing checks passed');
const cleanPath = new Function(script.match(/function cleanFavoritePath[^\n]+/)[0]+';return cleanFavoritePath')();
const intersection = new Function('cleanFavoritePath',script.match(/function intersectFavorites[^\n]+/)[0]+';return intersectFavorites')(cleanPath);
const intersectionItems=[{root:'r',path:'A.cbz',group:'g1'},{root:'r',path:'a.cbz',group:'g2'},{root:'r',path:'A.cbz',group:'g2'},{root:'r',path:'B.cbz',group:'g1'},{root:'other',path:'A.cbz',group:'g2'},{root:'r',path:'folder',group:'g1'},{root:'r',path:'folder',group:'g2'},{root:'r',path:'folder',group:'g3'}];
assert.equal(intersection(intersectionItems,['g1','g2']).length,2);
assert.equal(intersection(intersectionItems,['g1','g2','g3'])[0].path,'folder');
assert.equal(intersection(intersectionItems,['g1','absent']).length,0);
assert.equal(intersection(intersectionItems,['g1']).length,0);
assert.equal(intersection(intersectionItems,['g1','g1','g2']).length,2);
console.log('AND filtering: deduplication, normalized paths, distinct roots, folders, 2/3 groups and no matches passed');
const elements = new Map();
function makeElement(){return {children:[],style:{},value:'',classList:{add(){},remove(){},toggle(){}},append(...children){this.children.push(...children)},replaceChildren(...children){this.children=children},setAttribute(){}}}
const el=id=>{if(!elements.has(id))elements.set(id,makeElement());return elements.get(id)};

const groupState={favoriteMode:true,favoriteGroup:'',favoriteFolder:'',favoriteView:'folders',intersectionGroups:[],favoriteFolders:[],groups:[{id:'f',name:'Folder'},{id:'a',name:'A',parent:'f'},{id:'b',name:'B',parent:'a'},{id:'c',name:'C'}],favorites:[],listPage:1,layout:'thumb'};
const folderLookup=new Function('state',script.match(/function folderForGroup[^\n]+/)[0]+';return folderForGroup')(groupState);
const collection=new Function(script.match(/function favoriteCollectionEntries[^\n]+/)[0]+';return favoriteCollectionEntries')();
assert.deepEqual(collection(groupState).map(e=>e.data.id),['f','c']);
groupState.favoriteGroup='f';assert.deepEqual(collection(groupState).map(e=>e.data.id),['a']);
groupState.favoriteGroup='';groupState.favoriteView='groups';assert.equal(collection(groupState).length,4);
assert.equal(collection(groupState,'b')[0].data.id,'b');
groupState.favorites=[{root:'r',path:'shared',group:'a'},{root:'r',path:'shared',group:'b'},{root:'r',path:'other',group:'c'}];
groupState.favoriteView='folders';groupState.showDescendants=true;
assert.equal(collection(groupState).filter(e=>e.type==='item').length,3);
groupState.favoriteGroup='f';assert.deepEqual(collection(groupState).filter(e=>e.type==='item').map(e=>e.group.id),['a','b']);
groupState.favoriteGroup='a';groupState.showDescendants=false;assert.deepEqual(collection(groupState).map(e=>e.type),['group','item']);
const pathLabel=new Function('state','$',script.match(/function updatePathLabel[^\n]+/)[0]+';return updatePathLabel')(groupState,el);
groupState.favoriteGroup='b';pathLabel();assert.equal(el('crumb').textContent,'');
groupState.intersectionGroups=['a','b'];pathLabel();assert.equal(el('crumb').textContent,'');
groupState.favoriteMode=false;groupState.root={name:'Media',path:'D:/Media'};groupState.path='books';pathLabel();assert.equal(el('crumb').textContent,'D:/Media'+String.fromCharCode(92)+'books');
assert.equal(filter({kind:'comic',name:'book.cbz'},'archive','',true),true);
assert.equal(filter({kind:'archive',name:'book.tar.gz'},'other','tar.gz',true),true);
assert.equal(filter({kind:'image',name:'book.png'},'other','tar.gz',true),false);
let descending=false;el('sortby').value='size';
const sorter=new Function('$','sortDescending',script.match(/function sortMedia[^\n]+/)[0]+';return sortMedia')(el,false);
assert.deepEqual(sorter([{name:'big',size:10},{name:'small',size:1}]).map(i=>i.name),['small','big']);
el('sortby').value='created';assert.deepEqual(sorter([{name:'new',created:'2025-02-01'},{name:'old',created:'2024-01-01'}]).map(i=>i.name),['old','new']);
console.log('Nested group descendants, breadcrumb, extension and date/size sorting checks passed');
const permissionState={admin:false,permissions:{}};
const permissionAllowed=new Function('state',script.match(/function allowed[^\n]+/)[0]+';return allowed')(permissionState);
const sectionPermission=new Function('state','allowed','$',script.match(/function sectionAllowed[^\n]+/)[0]+';return sectionAllowed')(permissionState,permissionAllowed,()=>({classList:{contains:()=>true}}));
assert.equal(sectionPermission('library'),true);assert.equal(sectionPermission('settings'),false);assert.equal(sectionPermission('connections'),true);
permissionState.permissions={renameRoots:true};assert.equal(sectionPermission('management'),true);assert.equal(sectionPermission('connections'),true);
permissionState.permissions={approveDevices:true,sessions:true};assert.equal(sectionPermission('connections'),true);assert.equal(sectionPermission('settings'),false);assert.equal(sectionPermission('appearance'),false);
permissionState.permissions={favorites:true};assert.equal(permissionAllowed('favorites'),true);assert.equal(sectionPermission('connections'),true);
permissionState.admin=true;assert.equal(sectionPermission('settings'),true);assert.equal(permissionAllowed('renameRoots'),true);
console.log('Delegated UI sections stay separate from local administrator settings');
