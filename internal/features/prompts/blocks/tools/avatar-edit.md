修改当前头像或某张候选，生成 1 张。user_request 逐字传用户原话；改某张候选时传 candidate_id，参考某张图片的服装或造型时传 look_image。要换全新形象时用 avatar.create。候选图自动展示，回复中不重复发图，note 非空时转述给用户。返回后请用户确认，用户原话已要求直接换上时可接着调用 avatar.set。

若返回 unavailable，按 image_reason 说明原因和设置位置，不让用户挑选。