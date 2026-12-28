// 补充 react-syntax-highlighter 类型声明——上游 @types/react-syntax-highlighter
// 漏掉的部分（cobol 等）。这些模块在 dist/esm/languages/prism/ 下都存在，
// 但 DefinitelyTyped 上的类型没覆盖，所以本地补一下 ambient 声明。
//
// 新增语言时如果遇到 "Could not find a declaration file" 错误，按以下模式追加即可。

declare module 'react-syntax-highlighter/dist/esm/languages/prism/cobol' {
  const grammar: any;
  export default grammar;
}

declare module 'react-syntax-highlighter/dist/esm/languages/prism/crystal' {
  const grammar: any;
  export default grammar;
}
