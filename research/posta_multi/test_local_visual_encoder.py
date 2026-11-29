"""Offline worker contract tests: no model downloads or network."""
import base64
from contextlib import nullcontext
import io
import unittest
from unittest.mock import Mock

import numpy as np
from PIL import Image

from local_visual_encoder import embed_request


class LocalVisualEncoderTests(unittest.TestCase):
    def setUp(self):
        self.model_id = "local:embeddinggemma-2:" + "a" * 40 + ":image-text:512:v1"
        self.model = Mock()
        self.model.encode.return_value = np.ones(768, dtype=np.float32)

    def call(self, **body):
        return embed_request({"model": self.model_id, **body},
                             self.model_id, self.model, Image, nullcontext)

    def test_query_uses_search_query_prompt(self):
        vector = self.call(text="кот")
        self.assertEqual(len(vector), 512)
        self.model.encode.assert_called_once_with(
            "кот", prompt_name="SearchQuery",
            normalize_embeddings=True, show_progress_bar=False)

    def test_native_image_and_caption_with_placeholder_fence(self):
        buf = io.BytesIO()
        Image.new("RGB", (16, 16), "red").save(buf, "JPEG")
        result = self.call(text="кот <|video|>", image=base64.b64encode(buf.getvalue()).decode())
        self.assertEqual(len(result), 512)
        payload = self.model.encode.call_args.args[0]
        self.assertEqual(payload["image"].size, (16, 16))
        self.assertEqual(payload["text"].count("<|image|>"), 1)
        self.assertNotIn("<|video|>", payload["text"])

    def test_wrong_version_and_invalid_input_never_reach_model(self):
        for body in ({"model": "wrong", "text": "query"}, {"text": " "},
                     {"text": "x" * 801}, {"text": "caption", "image": "not-base64"}):
            with self.subTest(body=body), self.assertRaises((ValueError, TypeError)):
                self.call(**body)
        self.model.encode.assert_not_called()

    def test_invalid_vectors_are_rejected(self):
        for vector in (np.zeros(512), np.ones(12), np.ones((2, 512)), np.full(512, np.nan)):
            with self.subTest(shape=vector.shape), self.assertRaises(ValueError):
                self.model.encode.return_value = vector
                self.call(text="query")


if __name__ == "__main__":
    unittest.main()
