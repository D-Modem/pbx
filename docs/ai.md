# AI servers (GPU)

D-PBX can send its AI work to one or more AI servers, for example a
server with a GPU. The AI servers do this work:

- Speech recognition (`asr`): voicemail transcripts and the `listen()`
  function of the scripts ([asr.md](asr.md)).
- Text to speech (`tts`): the speech of the voice menus, reminders and
  other voice apps ([ivr.md](ivr.md)).
- The language model (`llm`): the summaries of the call recordings
  ([cdr.md](cdr.md#transcripts-and-summaries)) and the AI
  receptionist ([receptionist.md](receptionist.md)).

D-PBX does not include an AI engine. Each AI server runs an open
server that has the HTTP API of OpenAI. These servers work:

| Server | Tasks | Endpoint |
| --- | --- | --- |
| [Speaches](https://speaches.ai) | `asr`, `tts` | `/v1/audio/transcriptions`, `/v1/audio/speech` |
| [Ollama](https://docs.ollama.com/api/openai) | `llm` | `/v1/chat/completions` |
| [vLLM](https://docs.vllm.ai) | `llm` | `/v1/chat/completions` |
| [LocalAI](https://localai.io) | `asr`, `tts`, `llm` | all three |

## How it works

For each request, D-PBX selects the server that does the task, is up,
and has the fewest requests that run now. If two servers are equal,
the first server in the list gets the request.

A server fails when D-PBX cannot connect to it, when the request is
longer than `timeout`, or when the server answers with status 408,
429 or 5xx. Then:

1. The server is down for `down` seconds. It gets no requests in this
   time.
2. The same request goes to the next server.
3. After the down time, the server gets requests again.

Other answers, for example 400, are errors of the request. The next
server does not get the request.

When all the servers for a task are down, the local engine does the
work, so that the calls continue:

- Speech recognition uses the `asr` object, if it is in the
  configuration.
- Text to speech uses the `tts` program, or flite. D-PBX does not
  cache this speech, so the next request goes to the AI servers again.

## Configuration

Add an `"ai"` object to the configuration file of `dpbx serve`. This
example has two GPU servers. Each server runs Speaches and Ollama:

    "ai": {
      "servers": [
        { "url": "http://gpu1:8000", "tasks": ["asr", "tts"] },
        { "url": "http://gpu1:11434", "tasks": ["llm"] },
        { "url": "http://gpu2:8000", "tasks": ["asr", "tts"] },
        { "url": "http://gpu2:11434", "tasks": ["llm"] }
      ],
      "asr_model": "Systran/faster-whisper-small",
      "tts_model": "speaches-ai/Kokoro-82M-v1.0-ONNX",
      "tts_voice": "af_heart",
      "llm_model": "llama3.1:8b"
    },
    "asr": { "command": ["whisper-cli", "-m", "/opt/whisper/ggml-base.en.bin",
                         "-nt", "-np", "-l", "{lang}", "-f", "{in}"] }

| Field | Default | Meaning |
| --- | --- | --- |
| `servers` | | The AI servers. Each server has `url`, `key` and `tasks`. |
| `servers[].url` | | The base address, `http://` or `https://`. D-PBX adds the path, for example `/v1/audio/speech`. |
| `servers[].key` | | The bearer token. Leave it out for a server with no log-in. |
| `servers[].tasks` | all | The work that the server does: `asr`, `tts` and `llm`. |
| `asr_model` | `whisper-1` | The speech recognition model |
| `tts_model` | `tts-1` | The text to speech model |
| `tts_voice` | `alloy` | The voice |
| `llm_model` | | The language model. Leave it out for no language model. |
| `timeout` | `120` | The longest time of one request, in seconds |
| `down` | `30` | The time that a server is down after a failure, in seconds |
| `no_pull` | `false` | Do not download the models at the start ([Model downloads](#model-downloads)) |

With the `ai` object, the `asr` and `tts` objects are the local
fallback. A change to the `ai` object needs a restart of
`dpbx serve`.

## Model downloads

When `dpbx serve` starts, each AI server downloads the models of its
tasks, if it does not have them. The downloads run in the background,
so the calls start at once. Until a server has its models, its
requests can fail, and the next server or the local engine does the
work.

| Task | API | What D-PBX does |
| --- | --- | --- |
| `asr`, `tts` | Speaches | `GET /v1/models/{model}`. When the answer is 404, `POST /v1/models/{model}` downloads the model. |
| `llm` | Ollama | `POST /api/pull` with the model. |

A server with no download API, for example vLLM, loads its model when
it starts: D-PBX does nothing. The model names of the OpenAI service,
for example `whisper-1`, need no download.

If a download fails, for example because the server is not on, D-PBX
tries again after 5 minutes. `GET /api/v1/ai` shows the state of each
server in `models`: `pulling`, `ready`, or `failed:` and the error.

A large language model can be many gigabytes. The first download can
take a long time. A model with a license that needs a log-in on
Hugging Face needs the token `HF_TOKEN` in the environment of Speaches.

## Set up a GPU server

These steps use a Linux server with an NVIDIA GPU, the NVIDIA driver,
Docker and the NVIDIA Container Toolkit.

1. Start Speaches for speech recognition and text to speech:

        docker run --detach --restart unless-stopped --name speaches \
          --publish 8000:8000 --gpus=all \
          --volume hf-hub-cache:/home/ubuntu/.cache/huggingface/hub \
          ghcr.io/speaches-ai/speaches:latest-cuda

2. Start Ollama for the language model:

        docker run --detach --restart unless-stopped --name ollama \
          --publish 11434:11434 --gpus=all \
          --volume ollama:/root/.ollama ollama/ollama

3. Add the server to the `ai` object, and restart `dpbx serve`. The
   server downloads the models ([Model downloads](#model-downloads)).

4. Make sure that D-PBX uses the server. Send
   `GET /api/v1/ai` to the control API ([api.md](api.md)). Each
   server shows `up`, `active`, `requests`, `failures` and `models`.

To add capacity, add more GPU servers with the same steps.

## Security and privacy

- The AI servers get the speech of the callers and the text of the
  prompts. Keep the AI servers on a private network, or use
  `https://` and a `key`.
- Speaches and Ollama have no log-in by default. Do not open their
  ports to the internet.
- With a cloud service, the audio leaves your network. Tell the
  callers if your law requires it.
