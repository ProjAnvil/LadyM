# LadyM 索引机制分析（已归档）

LadyM 已不再做代码索引（[LadyM#1](https://github.com/ProjAnvil/LadyM/issues/1)）：代码结构
（符号、调用关系、import）交给代码索引器，ProjAnvil 的项目用
[SCV](https://github.com/ProjAnvil/SCV)；LadyM 只做记忆存储。

需要「代码相关记忆」时，按 [README 的做法](../README.zh-CN.md#代码相关记忆) 把记忆挂到
代码实体的 key 上，而不是把代码结构存进 LadyM。

本文原先对旧索引器的实现分析与改进清单（repo map、跨文件引用、BM25、SCIP 后端等）已不适用，
随索引器一并移除。旧内容见 Git 历史（`cd903b3` 及之前的版本）。
