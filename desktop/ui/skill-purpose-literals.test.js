const test=require("node:test"),assert=require("node:assert/strict");
test("exact comparison picks quoted text and distinctive IDs, excluding everyday hyphenated prose",async()=>{
  const {purposeLiterals}=await import("./modules/skillPurposeLiterals.mjs");
  assert.deepEqual(purposeLiterals("Compare a low-cost end-to-end follow-up to a 3-day plan for Windows-11. Don't rewrite it."),[]);
  assert.deepEqual(purposeLiterals("CedarDial-QA-361 and MicaLoom-QA-704의 chart: “Plan A” plus `a=b`"),[
    {text:"Plan A",identifier:false},{text:"a=b",identifier:false},{text:"CedarDial-QA-361",identifier:true},{text:"MicaLoom-QA-704",identifier:true}
  ]);
  assert.deepEqual(purposeLiterals("'A B' or 「한글 문구」 and ‘spaces’"),[{text:"A B",identifier:false},{text:"한글 문구",identifier:false},{text:"spaces",identifier:false}]);
});
test("match exact case and spacing, returning only a verified first line",async()=>{
  const {literalLine}=await import("./modules/skillPurposeLiterals.mjs");
  const body="ref: AX-1279\r\ncode AX-127-old and KO-AX-127.\rUse AX-127의 결과.\nQuoted  Phrase";
  assert.equal(literalLine(body,{text:"AX-127",identifier:true}),3);
  assert.equal(literalLine(body,{text:"AX-12",identifier:true}),0);
  assert.equal(literalLine(body,{text:"Quoted  Phrase"}),4);
  assert.equal(literalLine(body,{text:"Quoted Phrase"}),0);
  assert.equal(literalLine(body,{text:"quoted  Phrase"}),0);
});
