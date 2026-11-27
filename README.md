# sr_transcription

Windows 向けの Go コマンドです。入力フォルダ直下の MP4 を手動実行で順に処理し、OpenAI の文字起こし API を使って発話を元の言語のままテキストにします。

## 準備と試験実行

Go 1.23 以降と FFmpeg を用意し、PowerShell から `go version` と `ffmpeg -version` が実行できることを確認します。

```powershell
Copy-Item config.example.json config.json
New-Item -ItemType Directory -Force input
go build -o sr_transcription.exe .
```

`config.json` に入力・出力・処理済みフォルダを設定し、録画が完了した MP4 を入力フォルダに置きます。相対パスは設定ファイルの場所を基準に解決します。出力先と処理済みフォルダは必要に応じて作成されます。`keywords` には配信者名やよく使う固有名詞を任意で登録できます。`silence_db` は無音判定のしきい値で、既定値は −45 dB です。小声が消える場合は値を下げてください。

API キーを作成したら、同じ PowerShell セッションで設定して実行します。以下は PowerShell 7.2 以降の例です。

```powershell
$env:OPENAI_API_KEY = Read-Host 'OpenAI API キー' -MaskInput
.\sr_transcription.exe -config config.json -limit 2
Remove-Item Env:OPENAI_API_KEY
```

`-limit 2` はファイル名順で最大 2 本を処理します。上限なしで実行する場合は `-limit` を省略します。ログに API へ送信した音声の時間が表示されます。試験の実際の料金は [OpenAI の Usage](https://platform.openai.com/usage) で確認できます。

## 出力と再実行

元動画と同じベース名の UTF-8 の .txt を出力します。文末の句点・疑問符・感嘆符で改行します。聞き取りにくい語は「［聞こえた語］」、判別できない箇所は「［聞き取り不能］」と表記するよう API に指示します。付与の精度は音声とモデルの認識結果に依存します。長い無音は前後の音を少し残して省き、全体が無音と判定された動画は空の .txt を保存します。

テキストが保存されると元動画を処理済みフォルダへ移動します。同名の既存ファイルは上書きしません。失敗した動画は入力フォルダに残り、他の動画の処理は続行します。文字起こしが完了した後に移動だけが失敗した場合は、出力フォルダの .sr-pending.json で終わる再開用ファイルを残したまま原因を解消し、再実行してください。音声を再送せずに再開します。

`go test ./...` では FFmpeg と模擬 API を使って、無音を含む MP4 の処理と移動失敗からの再開を確認できます。
