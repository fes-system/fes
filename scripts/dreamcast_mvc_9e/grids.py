"""Shared coverage checks for the retained Marvel fit."""
from review import *
from boards.de25nano.dreamcast import wet_area_routes as route
from itertools import product
import re
def rows(path):
    return [line.split('\t') for line in path.read_text().splitlines()]
def good(slack):
    v=Decimal(slack)
    check(v.is_finite() and v>=0,'slack '+slack)
    return v
def grid(items,expected):
    check(Counter(items)==Counter(expected),'missing, extra or duplicate grid entry')
