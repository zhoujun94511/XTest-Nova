# 系统照片选择器测试素材

`coffee.jpg` 是 Rachel Michetti 在 Pikolo Espresso Bar 拍摄的咖啡照片，以 CC0 提供。此处从 scikit-image 随包提供的图片转换为 JPEG。[scikit-image 原图说明](https://scikit-image.org/docs/stable/api/skimage.data.html#skimage.data.coffee)

在测试机上准备默认素材或指定自己的 JPEG 文件。

```powershell
.\fixtures\media\prepare-picker.ps1 -Serial <serial>
.\fixtures\media\prepare-picker.ps1 -Serial <serial> -Image <image.jpg>
```

将脚本返回的 64 位小写 SHA-256 填入场景的 `config.pickerFixtureSha256`。脚本检查设备文件内容和 MediaStore 索引。默认 Calorie 场景已配置随附照片。

探索器进入系统 Photo Picker 后，按“合集 → 来自此设备 → 专属相册”导航。每次点击前再次读取界面，核对素材哈希以及同名相册在本地媒体索引中的唯一性。多选界面只在已选中指定照片且总选择数为一时提交。执行阶段记录在步骤的 `description` 中。未配置、缺少素材、相册包含多张图或者界面无法唯一匹配时，探索器返回并继续尝试目标应用的其他路径。
