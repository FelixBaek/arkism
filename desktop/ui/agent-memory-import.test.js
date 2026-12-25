const {test}=require('node:test');const assert=require('node:assert/strict');const {run}=require('./agent-memory-import.js');
const drive=async replies=>{const notes=[];await run({invoke:async(_,{dryRun})=>replies[dryRun?0:1],ask:async()=>true,notice:t=>notes.push(t)});return notes;};
test('a null dry run shows the read error instead of throwing',async()=>{
 assert.deepEqual(await drive([null]),['기억 파일을 읽지 못했어요.']);
});
test('a null import reply shows the retry error instead of throwing',async()=>{
 assert.deepEqual(await drive([{statements:2,files:1},null]),['가져오는 중이에요.','가져오지 못했어요. 잠시 뒤 다시 시도해 주세요.']);
});
test('a normal import reports what was added, and for the rest a sentence for each reason with the places',async()=>{
 assert.deepEqual(await drive([{statements:3,files:2},{candidates:3,failed:0}]),['가져오는 중이에요.','검토 대기에 3개를 올렸어요.']);
 const at=(n)=>Array.from({length:n},(_,i)=>`.claude/CLAUDE.md:${i+5}`);
 const failed_by_reason={secret_detected:at(1),private_content:at(2),defense_blocked:at(3),candidate_daily_limit:at(70),no_answer:at(32),access_denied:at(5)};
 assert.deepEqual((await drive([{statements:120,files:2},{candidates:7,failed:113,failed_by_reason}])).at(-1).split('\n'),[
  '검토 대기에 7개를 올렸어요.',
  '1개는 키나 비밀번호처럼 보이는 값이 있어 저장하지 않았어요: .claude/CLAUDE.md:5',
  '2개는 <private> 표시가 있어 저장하지 않았어요: .claude/CLAUDE.md:5, .claude/CLAUDE.md:6',
  "3개는 '막을 내용' 규칙에 걸려 저장하지 않았어요: .claude/CLAUDE.md:5, .claude/CLAUDE.md:6, .claude/CLAUDE.md:7",
  '70개는 오늘 올릴 수 있는 수를 넘었어요. 내일 다시 가져오면 이어서 올려요.',
  '32개는 서버 답을 받지 못했어요. 잠시 뒤 다시 가져오면 이어서 올려요.',
  '5개는 저장하지 못했어요 (access_denied): .claude/CLAUDE.md:5, .claude/CLAUDE.md:6, .claude/CLAUDE.md:7 외 2개']);
});
test('nothing to import or a declined confirm stops before the real import',async()=>{
 assert.deepEqual(await drive([{statements:0}]),['새로 가져올 기억이 없어요.']);
 const calls=[];await run({invoke:async(...a)=>{calls.push(a);return {statements:1,files:1};},ask:async()=>false,notice:()=>{}});assert.equal(calls.length,1);
});
test('in the browser the flow is published on window for pages.js',()=>{
 const file=require.resolve('./agent-memory-import.js');delete require.cache[file];global.window={};
 try{require(file);assert.equal(typeof window.ArkismAgentMemoryImport.run,'function');}finally{delete global.window;delete require.cache[file];}
});
