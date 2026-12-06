-- 017 之后的 020：事件表单认领的多笔开销（分笔明细）
--
-- 背景：一场见面往往同时有晚饭、门票、打车多笔花费。
-- 旧模型只有一个 expense_transaction_id，表单只能填一个总数，
-- 分不清每一笔是什么、各花了多少。
--
-- form_expense_ids 存 JSON 数组，是「表单认领」的权威清单：
-- 保存事件时只增删改清单内的账，金钱页手工挂到本事件的 expense 概不插手
-- （口径与 016 的单笔指针一致，只是从 1 条变成 N 条）。
--
-- expense_transaction_id 保留为清单里第一笔的投影，兼容旧客户端与
-- eventColumns 里已有的认领列；读写以 form_expense_ids 为准。
--
-- 回填：已有单笔指针的事件，把该 id 放进数组。
ALTER TABLE events ADD COLUMN form_expense_ids TEXT NOT NULL DEFAULT '[]';
UPDATE events SET form_expense_ids = json_array(expense_transaction_id)
WHERE COALESCE(expense_transaction_id,'') <> '';
