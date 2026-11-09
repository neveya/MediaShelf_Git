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
const category = new Function('state',script.match(/function fileCategory[^\n]+/)[0]+';return fileCategory')({appearance:{extensions:{mp4:'video',cbz:'archive','tar.gz':'comic',gz:'archive'}}});
assert.equal(category({name:'BOOK.CBZ',kind:'comic'}),'archive');
assert.equal(category({name:'a.tar.gz',kind:'archive'}),'comic');
assert.equal(category({name:'a.unknown',kind:'file'}),'other');
assert.equal(category({name:'folder.mp4',kind:'folder'}),'folder');
console.log('4 configurable classification cases passed');
